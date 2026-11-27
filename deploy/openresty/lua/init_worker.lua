local loader = require "script_loader"

local RETRY_SECONDS = 1

local function load_gate(premature)
  if premature then return end
  local sha, err = loader.load()
  if sha then
    ngx.log(ngx.NOTICE, "Una 网关 Redis gate script 已加载")
    return
  end

  ngx.log(ngx.ERR, "Una 网关 gate script 预加载失败，将重试: ", err)
  local ok, timer_err = ngx.timer.at(RETRY_SECONDS, load_gate)
  if not ok then ngx.log(ngx.ERR, "Una 网关 gate script 重试调度失败: ", timer_err) end
end

-- shared dict 在 worker 间共享，只由 worker 0 负责预加载和失败重试。
if ngx.worker.id() == 0 then
  local ok, err = ngx.timer.at(0, load_gate)
  if not ok then ngx.log(ngx.ERR, "Una 网关 gate script 预加载调度失败: ", err) end
end
