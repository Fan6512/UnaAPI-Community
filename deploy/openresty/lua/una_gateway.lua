local hmac = require "resty.openssl.hmac"
local str = require "resty.string"
local redis_client = require "redis_client"
local script_loader = require "script_loader"
local gateway_limits = require "gateway_limits"

local function reply(status, code, message)
  ngx.status = status
  ngx.header.content_type = "application/json; charset=utf-8"
  ngx.say(require("cjson.safe").encode({ error = { code = code, message = message } }))
  return ngx.exit(status)
end

local function reply_limited(retry_after)
  ngx.header["Retry-After"] = tostring(math.max(1, math.floor(retry_after or 1)))
  return reply(429, "GATEWAY_LIMITED", "请求过于频繁，请稍后重试")
end

local function enforce_limit(ok, retry_after, err)
  if ok == true then return true end
  if ok == false then return nil, reply_limited(retry_after) end
  ngx.log(ngx.ERR, "Una 网关保护计数不可用: ", err)
  return nil, reply(503, "GATEWAY_PROTECTION_UNAVAILABLE", "网关保护服务暂时不可用")
end

local function single_header(headers, name)
  local value = headers[name]
  if type(value) == "table" then return nil, "duplicate" end
  if type(value) ~= "string" or value == "" then return nil end
  return value
end

local function credential()
  local args = ngx.req.get_uri_args(0)
  for _, name in ipairs({"key", "api_key", "access_token"}) do
    if args[name] ~= nil then return nil, "query" end
  end
  local headers = ngx.req.get_headers(0)
  local candidates = {}
  local authorization, auth_err = single_header(headers, "authorization")
  if auth_err then return nil, auth_err end
  if authorization then
    local token = authorization:match("^Bearer ([^%s,]+)$")
    if not token then return nil, "malformed" end
    candidates[#candidates + 1] = token
  end
  for _, name in ipairs({"x-api-key", "x-goog-api-key"}) do
    local value, err = single_header(headers, name)
    if err then return nil, err end
    if value then
      if value:find("%s") or value:find(",", 1, true) then return nil, "malformed" end
      candidates[#candidates + 1] = value
    end
  end
  if #candidates ~= 1 then return nil, "ambiguous" end
  local raw = candidates[1]
  if #raw < 16 or #raw > 256 or raw:sub(1, 7) ~= "sk-una-" then return nil, "invalid" end
  return raw
end

local function digest(secret, raw)
  local ctx, err = hmac.new(secret, "sha256")
  if not ctx then return nil, err end
  local ok, update_err = ctx:update(raw)
  if not ok then return nil, update_err end
  local value, final_err = ctx:final()
  if not value then return nil, final_err end
  return str.to_hex(value)
end

local function valid_hmac_version(value)
  return type(value) == "string"
    and #value >= 1
    and #value <= 16
    and value:match("^[A-Za-z0-9][A-Za-z0-9._-]*$") ~= nil
end

local function valid_positive_integer(value)
  return type(value) == "string" and value:match("^[1-9]%d*$") ~= nil
end

local function valid_redis_key(value)
  return type(value) == "string"
    and #value >= 1
    and #value <= 256
    and value:find("[%s%z]") == nil
end

local ip_ok, ip_retry_after, ip_err = gateway_limits.check_ip_rate()
if not enforce_limit(ip_ok, ip_retry_after, ip_err) then return end

local raw = credential()
if not raw then return reply(401, "INVALID_API_KEY", "API Key 无效") end

local current_secret = os.getenv("UNAAPI_KEY_HMAC_SECRET") or ""
local current_version = os.getenv("UNAAPI_KEY_HMAC_VERSION") or ""
local previous_secret = os.getenv("UNAAPI_KEY_HMAC_PREVIOUS_SECRET") or ""
local previous_version = os.getenv("UNAAPI_KEY_HMAC_PREVIOUS_VERSION") or ""
local migration_ttl_raw = os.getenv("HMAC_MIGRATION_MARKER_TTL_SECONDS") or "604800"
if #current_secret < 32 or not valid_hmac_version(current_version) then
  ngx.log(ngx.ERR, "Una 网关当前 HMAC secret/version 不可用")
  return reply(503, "GATEWAY_AUTH_UNAVAILABLE", "鉴权服务暂时不可用")
end
if (previous_secret == "") ~= (previous_version == "")
  or (previous_secret ~= "" and #previous_secret < 32)
  or (previous_version ~= "" and (not valid_hmac_version(previous_version) or previous_version == current_version)) then
  ngx.log(ngx.ERR, "Una 网关 previous HMAC secret/version 配置无效")
  return reply(503, "GATEWAY_AUTH_UNAVAILABLE", "鉴权服务暂时不可用")
end
if not valid_positive_integer(migration_ttl_raw) then
  ngx.log(ngx.ERR, "Una 网关 HMAC migration TTL 配置无效")
  return reply(503, "GATEWAY_AUTH_UNAVAILABLE", "鉴权服务暂时不可用")
end
local migration_ttl = tonumber(migration_ttl_raw)

local current_hash, hash_err = digest(current_secret, raw)
if not current_hash then
  ngx.log(ngx.ERR, "当前 HMAC 计算失败: ", hash_err)
  return reply(503, "GATEWAY_AUTH_UNAVAILABLE", "鉴权服务暂时不可用")
end
local previous_hash = string.rep("0", 64)
if previous_secret ~= "" then
  previous_hash, hash_err = digest(previous_secret, raw)
  if not previous_hash then
    ngx.log(ngx.ERR, "previous HMAC 计算失败: ", hash_err)
    return reply(503, "GATEWAY_AUTH_UNAVAILABLE", "鉴权服务暂时不可用")
  end
end

local limit_ok, limit_retry_after, limit_err = gateway_limits.acquire(current_hash)
if not enforce_limit(limit_ok, limit_retry_after, limit_err) then return end

local key_prefix = os.getenv("REDIS_API_KEY_PREFIX") or "una:{apikey}:lookup:"
local current_key = key_prefix .. current_version .. ":" .. current_hash
local previous_key
if previous_version ~= "" then
  previous_key = key_prefix .. previous_version .. ":" .. previous_hash
else
  previous_key = key_prefix .. "disabled:" .. previous_hash
end

local ready_key = os.getenv("REDIS_GATEWAY_READY_KEY") or "una:gateway_cache:ready"
local epoch_key = os.getenv("REDIS_GATEWAY_EPOCH_KEY") or "una:gateway_cache:epoch"
local ready_value = os.getenv("REDIS_GATEWAY_READY_VALUE") or "ready"
if not valid_redis_key(ready_key)
  or not valid_redis_key(epoch_key)
  or ready_key == epoch_key
  or type(ready_value) ~= "string"
  or #ready_value < 1
  or #ready_value > 64
  or ready_value:find("[%s%z]") then
  ngx.log(ngx.ERR, "Una 网关 ready/epoch 配置无效")
  return reply(503, "GATEWAY_CACHE_UNAVAILABLE", "鉴权缓存暂时不可用")
end

local sha = ngx.shared.una_gateway:get("gate_sha")
if not sha then return reply(503, "GATEWAY_CACHE_UNAVAILABLE", "鉴权缓存暂时不可用") end

local red, redis_err, cfg = redis_client.connect()
if not red then
  ngx.log(ngx.ERR, "Redis gate 不可用: ", redis_err)
  return reply(503, "GATEWAY_CACHE_UNAVAILABLE", "鉴权缓存暂时不可用")
end

local idempotency_key = ngx.req.get_headers()["idempotency-key"]
local image_replay = ngx.var.una_internal_inference == "business-api:8081"
  and ngx.var.uri == "/v1/images/generations" and ngx.req.get_method() == "POST"
  and type(idempotency_key) == "string" and #idempotency_key == 32 and not idempotency_key:find("[^0-9a-fA-F]")
local args = {
  os.getenv("REDIS_USER_STATUS_PREFIX") or "una:user_status:",
  os.getenv("REDIS_WALLET_BALANCE_PREFIX") or "una:wallet_balance:",
  current_version,
  previous_version,
  os.getenv("REDIS_HMAC_MIGRATION_STREAM") or "una:hmac_migrations",
  os.getenv("REDIS_HMAC_MIGRATION_MARKER_PREFIX") or "una:hmac_migration_marker:",
  migration_ttl,
  current_hash,
  ready_value,
  image_replay and "image_replay" or ""
}

local result, eval_err = red:evalsha(
  sha,
  4,
  current_key,
  previous_key,
  ready_key,
  epoch_key,
  unpack(args)
)
if not result and eval_err and eval_err:find("NOSCRIPT", 1, true) then
  -- SCRIPT LOAD 与唯一一次重试必须复用刚刚返回 NOSCRIPT 的同一 Redis 连接。
  local reloaded, reload_err = script_loader.load(red)
  if reloaded then
    result, eval_err = red:evalsha(
      reloaded,
      4,
      current_key,
      previous_key,
      ready_key,
      epoch_key,
      unpack(args)
    )
  else
    eval_err = reload_err
  end
end

if not result then
  redis_client.close(red)
  ngx.log(ngx.ERR, "Redis gate EVALSHA 失败: ", eval_err)
  return reply(503, "GATEWAY_CACHE_UNAVAILABLE", "鉴权缓存暂时不可用")
end
redis_client.keepalive(red, cfg)

local code = result[1]
if code == "ALLOW" or code == "ALLOW_OLD_HMAC" or code == "IMAGE_REPLAY_ONLY" and image_replay then
  if ngx.var.uri:sub(1, 11) == "/v1/images/" and ngx.var.uri ~= "/v1/images/generations" then
    return reply(400, "INVALID_IMAGE_REQUEST", "图片操作未获支持")
  end
  if ngx.var.uri == "/v1/images/generations" then
    if ngx.req.get_method() ~= "POST" then
      return reply(405, "METHOD_NOT_ALLOWED", "图片生成仅支持 POST")
    end
    ngx.req.read_body()
    local body = ngx.req.get_body_data()
    if not body then
      local path = ngx.req.get_body_file()
      if path then
        local file = io.open(path, "rb")
        if not file then return reply(503, "IMAGE_BODY_UNAVAILABLE", "请求内容暂时不可用") end
        body = file:read("*a")
        file:close()
      end
    end
    local request = body and require("cjson.safe").decode(body)
    if type(request) ~= "table" or type(request.model) ~= "string" or #request.model > 100 or not request.model:find("%S")
      or type(request.prompt) ~= "string" or not request.prompt:find("%S")
      or (request.n ~= nil and request.n ~= 1) then
      return reply(400, "INVALID_IMAGE_REQUEST", "需要支持的模型、非空 prompt 和 n=1")
    end
    local allowed = { model=true, prompt=true, n=true, size=true, response_format=true, watermark=true, prompt_extend=true }
    for name in pairs(request) do
      if not allowed[name] then
        return reply(400, "INVALID_IMAGE_REQUEST", "图片参数未获支持")
      end
    end
    if (request.size ~= nil and (type(request.size) ~= "string" or #request.size == 0 or #request.size > 11))
      or (request.response_format ~= nil and request.response_format ~= "url" and request.response_format ~= "b64_json")
      or (request.watermark ~= nil and type(request.watermark) ~= "boolean")
      or (request.prompt_extend ~= nil and type(request.prompt_extend) ~= "boolean") then
      return reply(400, "INVALID_IMAGE_REQUEST", "图片参数类型或取值无效")
    end
  end
  ngx.var.una_user_id = result[2]
  ngx.var.una_api_key_id = result[3]
  ngx.var.una_hmac_migrated = code == "ALLOW_OLD_HMAC" and "1" or "0"
  -- 所有受支持凭据统一归一化为唯一上游 Authorization 合同。
  ngx.req.set_header("Authorization", "Bearer " .. raw)
  ngx.req.clear_header("x-api-key")
  ngx.req.clear_header("x-goog-api-key")
  ngx.req.clear_header("X-Una-Image-Binding")
  ngx.req.clear_header("X-Una-Image-Profile")
  ngx.req.clear_header("X-Una-Image-Replay-Only")
  if code == "IMAGE_REPLAY_ONLY" then ngx.req.set_header("X-Una-Image-Replay-Only", "1") end
  return
elseif code == "INVALID_KEY" or code == "KEY_REVOKED" then
  return reply(401, "INVALID_API_KEY", "API Key 无效")
elseif code == "USER_INACTIVE" then
  return reply(403, "USER_INACTIVE", "账户当前不可用")
elseif code == "INSUFFICIENT_BALANCE" then
  return reply(402, "INSUFFICIENT_BALANCE", "账户余额不足")
elseif code == "CACHE_NOT_READY" then
  ngx.log(ngx.ERR, "Redis 网关缓存未 ready 或 epoch 无效")
  return reply(503, "GATEWAY_CACHE_NOT_READY", "鉴权缓存暂时不可用")
else
  ngx.log(ngx.ERR, "Redis gate fail-closed 结果: ", tostring(code))
  return reply(503, "GATEWAY_CACHE_INCOMPLETE", "鉴权缓存暂时不可用")
end
