-- UnaAPI Redis 鉴权与余额闸门。
-- 正常请求只执行一次 EVALSHA；raw API Key 和 HMAC secret 不进入 Redis。
local INVALID_KEY = "INVALID_KEY"
local KEY_REVOKED = "KEY_REVOKED"
local USER_INACTIVE = "USER_INACTIVE"
local INSUFFICIENT_BALANCE = "INSUFFICIENT_BALANCE"
local CACHE_NOT_READY = "CACHE_NOT_READY"
local CACHE_INCOMPLETE = "CACHE_INCOMPLETE"
local CONSISTENCY_CONFLICT = "CONSISTENCY_CONFLICT"
local ALLOW = "ALLOW"
local ALLOW_OLD_HMAC = "ALLOW_OLD_HMAC"

local function valid_hex(value, length)
  return type(value) == "string"
    and string.len(value) == length
    and string.match(value, "^[0-9a-f]+$") ~= nil
end

local function valid_id(value)
  return valid_hex(value, 32)
end

local function valid_positive_integer(value)
  if type(value) ~= "string" then value = tostring(value or "") end
  return string.match(value, "^[1-9]%d*$") ~= nil
end

local function valid_epoch(value)
  return type(value) == "string"
    and string.len(value) >= 1
    and string.len(value) <= 20
    and string.match(value, "^[1-9]%d*$") ~= nil
end

local function valid_hmac_version(value)
  return type(value) == "string"
    and string.len(value) >= 1
    and string.len(value) <= 16
    and string.match(value, "^[A-Za-z0-9][A-Za-z0-9._-]*$") ~= nil
end

local function redis_key_type(key)
  local result = redis.call("TYPE", key)
  if type(result) == "table" then return result.ok end
  return result
end

local function decode_lookup(value)
  if not value then return nil, INVALID_KEY end
  local ok, item = pcall(cjson.decode, value)
  if not ok or type(item) ~= "table" then return nil, CACHE_INCOMPLETE end
  if not valid_id(item.api_key_id) or not valid_id(item.user_id) then return nil, CACHE_INCOMPLETE end
  if item.status ~= "active" and item.status ~= "revoked" then return nil, CACHE_INCOMPLETE end
  return item
end

-- 金额保持字符串，避免 Lua number 精度参与余额闸门。
local function canonical_amount(value)
  if type(value) ~= "string" or value == "" then return nil end
  local negative = string.sub(value, 1, 1) == "-"
  local body = negative and string.sub(value, 2) or value
  local whole, fraction = string.match(body, "^(%d+)%.(%d%d%d%d)$")
  if not whole then return nil end
  if string.len(whole) > 1 and string.sub(whole, 1, 1) == "0" then return nil end
  local nonzero = string.find(whole, "[1-9]") ~= nil or string.find(fraction, "[1-9]") ~= nil
  if not nonzero then return "zero" end
  if negative then return "negative" end
  return "positive"
end

-- 全量缓存发布者必须先完成重建，再发布正整数 epoch 和 ready marker。
if redis_key_type(KEYS[3]) ~= "string" or redis_key_type(KEYS[4]) ~= "string" then
  return {CACHE_NOT_READY}
end
local ready_value = redis.call("GET", KEYS[3])
local epoch_value = redis.call("GET", KEYS[4])
if type(ARGV[9]) ~= "string"
  or string.len(ARGV[9]) < 1
  or string.len(ARGV[9]) > 64
  or ready_value ~= ARGV[9]
  or not valid_epoch(epoch_value) then
  return {CACHE_NOT_READY}
end

local current_raw = redis.call("GET", KEYS[1])
local previous_raw = redis.call("GET", KEYS[2])
if not current_raw and not previous_raw then return {INVALID_KEY} end

local current, current_error = decode_lookup(current_raw)
if current_error and current_raw then return {current_error} end
local previous, previous_error = decode_lookup(previous_raw)
if previous_error and previous_raw then return {previous_error} end
if current and previous then
  if current.api_key_id ~= previous.api_key_id or current.user_id ~= previous.user_id or current.status ~= previous.status then
    return {CONSISTENCY_CONFLICT}
  end
end

local selected = current or previous
local used_previous = not current and previous ~= nil
if selected.status ~= "active" then return {KEY_REVOKED} end

local user_key = ARGV[1] .. selected.user_id
local user_fields = redis.call("HMGET", user_key, "user_id", "status", "provisioning_status", "version")
if not user_fields[1] or not user_fields[2] or not user_fields[3] or not user_fields[4] then
  return {CACHE_INCOMPLETE}
end
if not valid_id(user_fields[1]) or not valid_positive_integer(user_fields[4]) then
  return {CACHE_INCOMPLETE}
end
if user_fields[2] ~= "active" and user_fields[2] ~= "suspended" and user_fields[2] ~= "closed" then
  return {CACHE_INCOMPLETE}
end
if user_fields[3] ~= "token_pending" and user_fields[3] ~= "ready" and user_fields[3] ~= "failed" then
  return {CACHE_INCOMPLETE}
end
if user_fields[1] ~= selected.user_id then return {CONSISTENCY_CONFLICT} end
if user_fields[2] ~= "active" then return {USER_INACTIVE} end

local wallet_key = ARGV[2] .. selected.user_id
local wallet_fields = redis.call("HMGET", wallet_key, "user_id", "wallet_id", "balance", "freeze_balance", "version")
if not wallet_fields[1] or not wallet_fields[2] or not wallet_fields[3] or not wallet_fields[4] or not wallet_fields[5] then
  return {CACHE_INCOMPLETE}
end
if not valid_id(wallet_fields[1]) or not valid_id(wallet_fields[2]) or not valid_positive_integer(wallet_fields[5]) then
  return {CACHE_INCOMPLETE}
end
local balance_state = canonical_amount(wallet_fields[3])
local freeze_state = canonical_amount(wallet_fields[4])
if not balance_state or not freeze_state or freeze_state == "negative" then
  return {CACHE_INCOMPLETE}
end
if wallet_fields[1] ~= selected.user_id then return {CONSISTENCY_CONFLICT} end
if balance_state ~= "positive" then
  if ARGV[10] ~= "image_replay" then return {INSUFFICIENT_BALANCE} end
  return {"IMAGE_REPLAY_ONLY", selected.user_id, selected.api_key_id}
end

if used_previous then
  -- 网关只发送幂等迁移请求；Business Worker 先更新 MySQL，再发布 current lookup。
  if not valid_hmac_version(ARGV[3]) or not valid_hmac_version(ARGV[4])
    or not valid_positive_integer(ARGV[7]) or not valid_hex(ARGV[8], 64) then
    return {CACHE_INCOMPLETE}
  end
  local marker_key = ARGV[6] .. selected.api_key_id .. ":" .. ARGV[3]
  local stream_type = redis_key_type(ARGV[5])
  local marker_type = redis_key_type(marker_key)
  if (stream_type ~= "none" and stream_type ~= "stream")
    or (marker_type ~= "none" and marker_type ~= "string") then
    return {CACHE_INCOMPLETE}
  end
  local marked = redis.call("SET", marker_key, "1", "EX", ARGV[7], "NX")
  if marked then
    redis.call("XADD", ARGV[5], "*",
      "api_key_id", selected.api_key_id,
      "user_id", selected.user_id,
      "from_version", ARGV[4],
      "to_version", ARGV[3],
      "lookup_hash", ARGV[8])
  end
  return {ALLOW_OLD_HMAC, selected.user_id, selected.api_key_id, ARGV[4]}
end
return {ALLOW, selected.user_id, selected.api_key_id, ARGV[3]}
