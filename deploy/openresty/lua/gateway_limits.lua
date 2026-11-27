local _M = {}
local cached_config

local GLOBAL_CONCURRENCY_KEY = "concurrency:global"
local CTX_KEY = "una_gateway_limits_acquired"

local function positive_integer(name, default_value, maximum)
  local raw = os.getenv(name)
  if raw == nil or raw == "" then raw = default_value end
  if type(raw) ~= "string" or not raw:match("^[1-9]%d*$") then
    return nil, name .. " 必须是正整数"
  end
  local value = tonumber(raw)
  if not value or value > maximum then return nil, name .. " 超出允许范围" end
  return value
end

local function config()
  if cached_config then return cached_config end
  local cfg = {}
  local err
  local trust_proxy = os.getenv("UNA_GATEWAY_TRUST_PROXY_CLIENT_IP") or "false"
  if trust_proxy ~= "true" and trust_proxy ~= "false" then return nil, "UNA_GATEWAY_TRUST_PROXY_CLIENT_IP 必须是 true 或 false" end
  cfg.trust_proxy_client_ip = trust_proxy == "true"
  cfg.ip_rate, err = positive_integer("UNA_GATEWAY_IP_RATE_LIMIT", "60", 10000000)
  if not cfg.ip_rate then return nil, err end
  cfg.ip_window, err = positive_integer("UNA_GATEWAY_IP_RATE_WINDOW_SECONDS", "60", 3600)
  if not cfg.ip_window then return nil, err end
  cfg.key_rate, err = positive_integer("UNA_GATEWAY_KEY_RATE_LIMIT", "120", 10000000)
  if not cfg.key_rate then return nil, err end
  cfg.key_window, err = positive_integer("UNA_GATEWAY_KEY_RATE_WINDOW_SECONDS", "60", 3600)
  if not cfg.key_window then return nil, err end
  cfg.global_concurrency, err = positive_integer("UNA_GATEWAY_GLOBAL_CONCURRENCY_LIMIT", "64", 1000000)
  if not cfg.global_concurrency then return nil, err end
  cfg.key_concurrency, err = positive_integer("UNA_GATEWAY_KEY_CONCURRENCY_LIMIT", "8", 1000000)
  if not cfg.key_concurrency then return nil, err end
  cfg.concurrency_retry_after, err = positive_integer("UNA_GATEWAY_CONCURRENCY_RETRY_AFTER_SECONDS", "1", 3600)
  if not cfg.concurrency_retry_after then return nil, err end
  cached_config = cfg
  return cached_config
end

local function dictionary()
  local dict = ngx.shared.una_gateway_limits
  if not dict then return nil, "una_gateway_limits shared dict 不可用" end
  return dict
end

local function take_rate(dict, prefix, identity, limit, window)
  local now = ngx.time()
  local bucket = math.floor(now / window)
  local counter_key = prefix .. ":" .. identity .. ":" .. bucket
  local count, err = dict:incr(counter_key, 1, 0, window + 1)
  if not count then return nil, nil, "速率计数失败: " .. (err or "unknown") end
  if count > limit then
    local retry_after = window - (now % window)
    if retry_after < 1 then retry_after = 1 end
    return false, retry_after
  end
  return true
end

local function decrement(dict, key)
  local value, err = dict:incr(key, -1)
  if not value then return nil, err or "unknown" end
  if value < 0 then return nil, "并发计数出现负值" end
  return true
end

function _M.check_ip_rate()
  local cfg, config_err = config()
  if not cfg then return nil, nil, config_err end
  local dict, dict_err = dictionary()
  if not dict then return nil, nil, dict_err end
  local remote_addr = ngx.var.remote_addr or ""
  if cfg.trust_proxy_client_ip then
    local forwarded = ngx.req.get_headers(0)["x-real-ip"]
    if type(forwarded) ~= "string" or forwarded == "" or #forwarded > 64
      or forwarded:find("[%s,%z]")
      or (not forwarded:match("^%d+%.%d+%.%d+%.%d+$") and not forwarded:match("^[0-9A-Fa-f:%%.]+$")) then
      return nil, nil, "受信代理未提供有效 X-Real-IP"
    end
    remote_addr = forwarded
  end
  if remote_addr == "" or #remote_addr > 64 then return nil, nil, "客户端 IP 不可用" end
  return take_rate(dict, "rate:ip", remote_addr, cfg.ip_rate, cfg.ip_window)
end

function _M.acquire(key_fingerprint)
  if type(key_fingerprint) ~= "string"
    or #key_fingerprint ~= 64
    or not key_fingerprint:match("^[0-9a-f]+$") then
    return nil, nil, "API Key 指纹无效"
  end

  local cfg, config_err = config()
  if not cfg then return nil, nil, config_err end
  local dict, dict_err = dictionary()
  if not dict then return nil, nil, dict_err end

  local rate_ok, retry_after, rate_err = take_rate(
    dict,
    "rate:key",
    key_fingerprint,
    cfg.key_rate,
    cfg.key_window
  )
  if rate_ok ~= true then return rate_ok, retry_after, rate_err end

  local global_count, global_err = dict:incr(GLOBAL_CONCURRENCY_KEY, 1, 0)
  if not global_count then return nil, nil, "全局并发计数失败: " .. (global_err or "unknown") end
  if global_count > cfg.global_concurrency then
    decrement(dict, GLOBAL_CONCURRENCY_KEY)
    return false, cfg.concurrency_retry_after
  end

  local key_counter = "concurrency:key:" .. key_fingerprint
  local key_count, key_err = dict:incr(key_counter, 1, 0)
  if not key_count then
    decrement(dict, GLOBAL_CONCURRENCY_KEY)
    return nil, nil, "Key 并发计数失败: " .. (key_err or "unknown")
  end
  if key_count > cfg.key_concurrency then
    decrement(dict, key_counter)
    decrement(dict, GLOBAL_CONCURRENCY_KEY)
    return false, cfg.concurrency_retry_after
  end

  ngx.ctx[CTX_KEY] = { key_counter = key_counter }
  return true
end

function _M.release()
  local acquired = ngx.ctx[CTX_KEY]
  if not acquired then return true end
  ngx.ctx[CTX_KEY] = nil

  local dict, dict_err = dictionary()
  if not dict then return nil, dict_err end
  local key_ok, key_err = decrement(dict, acquired.key_counter)
  local global_ok, global_err = decrement(dict, GLOBAL_CONCURRENCY_KEY)
  if not key_ok or not global_ok then
    return nil, "并发计数释放失败: key=" .. tostring(key_err) .. ", global=" .. tostring(global_err)
  end
  return true
end

return _M
