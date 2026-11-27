# NewAPI `/api/log` 调用示例（curl + Python）

供 PoC 校准与 CODEX 验证时手工探测 NewAPI 日志接口。所有示例假设：

- NewAPI 地址：`http://127.0.0.1:13001`（run-poc.sh 的发布地址）
- 管理接口鉴权 = **session cookie + `New-Api-User: <user_id>` 头**（登录响应 `.data.id`）
- 分页参数：`p`（页码，1 起；当前官方实现会把 0 兼容为第 1 页）+ `page_size`；时间过滤：`start_timestamp` / `end_timestamp`（unix 秒）

> 字段名/参数名以真实镜像响应为准（README「校准点」第 4 条）。不同 new-api
> 版本日志列表包裹层可能是 `.data.items`、`.data.records` 或直接 `.data`。

## 1. curl

```bash
BASE=http://127.0.0.1:13001
JAR=$(mktemp)

# 登录，拿 session cookie + user id
LOGIN=$(curl -sS -c "$JAR" -X POST "$BASE/api/user/login" \
  -H 'Content-Type: application/json' \
  --data '{"username":"root","password":"123456"}')
UID=$(echo "$LOGIN" | jq -r '.data.id')

# 拉第一页日志（管理员视角，全部用户）
curl -sS -b "$JAR" -H "New-Api-User: $UID" \
  "$BASE/api/log/?p=1&page_size=100" | jq '.'

# 按时间窗口增量拉取（水位线拉法核心参数）
START=$(( $(date +%s) - 600 ))   # 10 分钟前
END=$(date +%s)
curl -sS -b "$JAR" -H "New-Api-User: $UID" \
  "$BASE/api/log/?p=1&page_size=100&start_timestamp=$START&end_timestamp=$END" \
  | jq '.data.items // .data.records // .data'

# 只看消费类日志（type=2 通常为消费，以实际枚举为准）
curl -sS -b "$JAR" -H "New-Api-User: $UID" \
  "$BASE/api/log/?p=1&page_size=100&type=2" | jq '.'

# 翻页：第一页是 p=1，第二页是 p=2，继续递增直到返回空数组
curl -sS -b "$JAR" -H "New-Api-User: $UID" \
  "$BASE/api/log/?p=2&page_size=100" | jq '.'
```

## 2. Python（仅标准库，无第三方依赖）

```python
#!/usr/bin/env python3
"""NewAPI /api/log 增量拉取示例。与 analyze.py 同一套字段假设。"""
import json
import time
import urllib.request
from http.cookiejar import CookieJar

BASE = "http://127.0.0.1:13001"

jar = CookieJar()
opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))


def api(method: str, path: str, body: dict | None = None, user_id: int | None = None):
    req = urllib.request.Request(BASE + path, method=method)
    req.add_header("Content-Type", "application/json")
    if user_id is not None:
        req.add_header("New-Api-User", str(user_id))
    data = json.dumps(body).encode() if body is not None else None
    with opener.open(req, data=data, timeout=10) as resp:
        return json.loads(resp.read())


# 1) 登录
login = api("POST", "/api/user/login",
            {"username": "root", "password": "123456"})
assert login.get("success"), f"login failed: {login}"
user_id = login["data"]["id"]

# 2) 窗口拉取 + 翻页（水位线 + 重叠窗口的最小实现骨架）
def fetch_window(start_ts: int, end_ts: int, page_size: int = 100):
    """拉指定时间窗口内全部日志行，边界语义以校准结果为准。"""
    rows, p = [], 1
    while True:
        resp = api("GET",
                   f"/api/log/?p={p}&page_size={page_size}"
                   f"&start_timestamp={start_ts}&end_timestamp={end_ts}",
                   user_id=user_id)
        data = resp.get("data") or {}
        # 兼容三种包裹层
        items = (data.get("items") if isinstance(data, dict) else None) \
            or (data.get("records") if isinstance(data, dict) else None) \
            or (data if isinstance(data, list) else [])
        if not items:
            break
        rows.extend(items)
        p += 1
    return rows


now = int(time.time())
rows = fetch_window(now - 600, now)
print(f"fetched {len(rows)} rows")
for row in rows[:3]:
    print(json.dumps(row, ensure_ascii=False, indent=2))

# 3) 校准检查：逐行检查 analyze.py 关心的字段是否存在
BILLING_FIELDS = ("model_name", "prompt_tokens", "completion_tokens", "quota", "channel")
ATTRIBUTION_FIELD = "token_id"
required_fields = ("id", "created_at", ATTRIBUTION_FIELD, *BILLING_FIELDS)
if rows:
    missing = sorted({field for row in rows for field in required_fields
                      if field not in row})
    print("missing fields:", missing or "none — analyze.py 常量无需修改")
```

## 3. 校准时看什么

真实跑第一次重点核对（对应 README「校准点」）：

1. 登录响应里 user id 的路径是不是 `.data.id`。
2. 分页是否从 `p=1` 开始，以及日志列表包裹层是 `items` / `records` / 裸数组哪一种。
3. 日志行有没有 `id`、`created_at`、稳定正整数 `token_id`，计费五字段名是否与
   `analyze.py BILLING_FIELDS` 一致——字段不同只改对应单点常量。
4. `type` 枚举里消费日志的值（示例假设 2）。
5. 2026-07-18 对 `unaapi/new-api-batch-e:20260714-234019` 实测：
   `start_timestamp`/`end_timestamp` 单位为秒，窗口是闭区间
   `[start_timestamp, end_timestamp]`。更换镜像版本时重新运行边界探针。
