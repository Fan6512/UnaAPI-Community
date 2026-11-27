local redis = require "resty.redis"

local _M = {}
local cached_config

local function positive_integer(name, default_value, maximum)
  local raw = os.getenv(name)
  if raw == nil or raw == "" then raw = default_value end
  if type(raw) ~= "string" or not raw:match("^[1-9]%d*$") then
    return nil, name .. " 必须是正整数"
  end
  local value = tonumber(raw)
  if not value or value > maximum then
    return nil, name .. " 超出允许范围"
  end
  return value
end

local function non_negative_integer(name, default_value, maximum)
  local raw = os.getenv(name)
  if raw == nil or raw == "" then raw = default_value end
  if type(raw) ~= "string" or not raw:match("^%d+$") then
    return nil, name .. " 必须是非负整数"
  end
  local value = tonumber(raw)
  if not value or value > maximum then
    return nil, name .. " 超出允许范围"
  end
  return value
end

local function read_password_file(path)
  if #path > 1024 or path:find("%z") then
    return nil, "UNA_REDIS_PASSWORD_FILE 路径无效"
  end
  local file, open_err = io.open(path, "rb")
  if not file then
    return nil, "读取 Redis password file 失败: " .. (open_err or "unknown")
  end
  local value = file:read(4097)
  file:close()
  if not value or value == "" then
    return nil, "Redis password file 为空"
  end
  if #value > 4096 then
    return nil, "Redis password file 超过 4096 字节"
  end
  value = value:gsub("[\r\n]+$", "")
  if value == "" or value:find("[\r\n]") then
    return nil, "Redis password file 内容无效"
  end
  return value
end

local function load_config()
  if cached_config then return cached_config end

  local host = os.getenv("UNA_REDIS_HOST") or "redis"
  if host == "" or #host > 253 or host:find("[%s%z]") then
    return nil, "UNA_REDIS_HOST 无效"
  end

  local port, err = positive_integer("UNA_REDIS_PORT", "6379", 65535)
  if not port then return nil, err end
  local database
  database, err = non_negative_integer("UNA_REDIS_DATABASE", "0", 15)
  if not database then return nil, err end
  local connect_timeout
  connect_timeout, err = positive_integer("UNA_REDIS_CONNECT_TIMEOUT_MS", "100", 60000)
  if not connect_timeout then return nil, err end
  local send_timeout
  send_timeout, err = positive_integer("UNA_REDIS_SEND_TIMEOUT_MS", "100", 60000)
  if not send_timeout then return nil, err end
  local read_timeout
  read_timeout, err = positive_integer("UNA_REDIS_READ_TIMEOUT_MS", "200", 60000)
  if not read_timeout then return nil, err end
  local keepalive_timeout
  keepalive_timeout, err = positive_integer("UNA_REDIS_KEEPALIVE_TIMEOUT_MS", "60000", 3600000)
  if not keepalive_timeout then return nil, err end
  local pool_size
  pool_size, err = positive_integer("UNA_REDIS_POOL_SIZE", "200", 10000)
  if not pool_size then return nil, err end

  local password_file = os.getenv("UNA_REDIS_PASSWORD_FILE") or ""
  local password = os.getenv("UNA_REDIS_PASSWORD") or ""
  if password_file ~= "" and password ~= "" then
    return nil, "Redis 密码只能配置 password file 或环境变量之一"
  end
  if password_file ~= "" then
    password, err = read_password_file(password_file)
    if not password then return nil, err end
  end

  cached_config = {
    host = host,
    port = port,
    password = password,
    database = database,
    connect_timeout = connect_timeout,
    send_timeout = send_timeout,
    read_timeout = read_timeout,
    keepalive_timeout = keepalive_timeout,
    pool_size = pool_size,
    pool_name = "una_gateway_redis:" .. host .. ":" .. port .. ":" .. database
  }
  return cached_config
end

function _M.connect()
  local cfg, config_err = load_config()
  if not cfg then return nil, "config: " .. (config_err or "unknown") end

  local red = redis:new()
  red:set_timeouts(cfg.connect_timeout, cfg.send_timeout, cfg.read_timeout)
  local ok, err = red:connect(cfg.host, cfg.port, { pool = cfg.pool_name })
  if not ok then return nil, "connect: " .. (err or "unknown") end

  if cfg.password ~= "" then
    ok, err = red:auth(cfg.password)
    if not ok then
      red:close()
      return nil, "auth: " .. (err or "unknown")
    end
  end
  if cfg.database ~= 0 then
    ok, err = red:select(cfg.database)
    if not ok then
      red:close()
      return nil, "select: " .. (err or "unknown")
    end
  end
  return red, nil, cfg
end

function _M.keepalive(red, cfg)
  if not red then return end
  local ok = red:set_keepalive(cfg.keepalive_timeout, cfg.pool_size)
  if not ok then red:close() end
end

function _M.close(red)
  if red then red:close() end
end

return _M
