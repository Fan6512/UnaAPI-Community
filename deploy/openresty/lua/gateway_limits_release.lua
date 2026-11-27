local limits = require "gateway_limits"

local ok, err = limits.release()
if not ok then ngx.log(ngx.ERR, "Una 网关并发计数释放失败: ", err) end
