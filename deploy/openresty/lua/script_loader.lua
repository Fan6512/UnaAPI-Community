local redis_client = require "redis_client"

local _M = {}
local SCRIPT_PATH = os.getenv("UNA_GATE_SCRIPT_PATH") or "/usr/local/openresty/nginx/scripts/gate.lua"
local cached_script

local function gate_script()
  if cached_script then return cached_script end
  local file, file_err = io.open(SCRIPT_PATH, "rb")
  if not file then return nil, "打开 gate script 失败: " .. (file_err or "unknown") end
  local script = file:read("*a")
  file:close()
  if not script or script == "" then return nil, "gate script 为空" end
  cached_script = script
  return cached_script
end

-- 传入 red 时由调用方管理连接；NOSCRIPT 恢复必须走发生错误的同一连接。
function _M.load(red)
  local owns_connection = red == nil
  local cfg
  if owns_connection then
    local connect_err
    red, connect_err, cfg = redis_client.connect()
    if not red then return nil, connect_err end
  end

  local script, script_err = gate_script()
  if not script then
    if owns_connection then redis_client.close(red) end
    return nil, script_err
  end

  local sha, load_err = red:script("load", script)
  if not sha then
    if owns_connection then redis_client.close(red) end
    return nil, "SCRIPT LOAD 失败: " .. (load_err or "unknown")
  end

  ngx.shared.una_gateway:set("gate_sha", sha)
  if owns_connection then redis_client.keepalive(red, cfg) end
  return sha
end

return _M
