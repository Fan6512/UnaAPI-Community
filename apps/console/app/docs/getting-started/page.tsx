import { CodeTabs, DocsShell } from "@/components/docs-shell";

const curlExample = `curl https://api.unaapi.com/v1/chat/completions \\
  --connect-timeout 10 \\
  --max-time 60 \\
  -H "Authorization: Bearer una_your_api_key" \\
  -H "Content-Type: application/json" \\
  -d '{
    "model": "your-model-id",
    "messages": [{"role": "user", "content": "用一句话介绍 UnaAPI"}],
    "stream": false
  }'`;

const javascriptExample = `const controller = new AbortController();
const timer = setTimeout(() => controller.abort(), 60_000);

try {
  const response = await fetch("https://api.unaapi.com/v1/chat/completions", {
    method: "POST",
    headers: {
      "Authorization": "Bearer " + process.env.UNA_API_KEY,
      "Content-Type": "application/json",
    },
    body: JSON.stringify({
      model: "your-model-id",
      messages: [{ role: "user", content: "你好" }],
      stream: false,
    }),
    signal: controller.signal,
  });
  if (!response.ok) throw new Error("UnaAPI request failed: " + response.status);
  const data = await response.json();
  console.log(data.choices[0].message.content);
} finally {
  clearTimeout(timer);
}`;

const pythonExample = `import os
import requests

response = requests.post(
    "https://api.unaapi.com/v1/chat/completions",
    headers={
        "Authorization": f"Bearer {os.environ['UNA_API_KEY']}",
        "Content-Type": "application/json",
    },
    json={
        "model": "your-model-id",
        "messages": [{"role": "user", "content": "你好"}],
        "stream": False,
    },
    timeout=(10, 60),
)
response.raise_for_status()
print(response.json()["choices"][0]["message"]["content"])`;

export default function GettingStartedPage() {
  return (
    <DocsShell active="getting-started" title="快速开始" description="以下示例只使用 UnaAPI 公共接口、API Key 和公共模型别名。">
      <section className="docs-section"><h2>1. 选择公共模型别名</h2><p>打开模型广场，选择当前已启用的模型，并将示例中的 <code>your-model-id</code> 替换为对应公共别名。不要使用未出现在目录中的名称。</p></section>
      <section className="docs-section"><h2>2. 保存 API Key</h2><p>将 API Key 保存在服务端 Secret 或环境变量 <code>UNA_API_KEY</code> 中。不要写入前端代码、公开仓库、URL、日志或分析事件。</p></section>
      <section className="docs-section"><h2>3. 发送请求</h2><CodeTabs tabs={[{ label: "curl", code: curlExample }, { label: "JavaScript", code: javascriptExample }, { label: "Python", code: pythonExample }]} /></section>
      <section className="docs-section" id="reliability"><h2>超时、重试与流式</h2><ul><li>建议连接超时 10 秒、单次请求总超时 60 秒，并按业务场景调整。</li><li>仅对网络错误、HTTP 429 和 5xx 做有限次数重试；使用指数退避并加入随机抖动。</li><li>不要自动重试 400、401、403 等确定性客户端错误，先修正参数或凭据。</li><li>需要流式输出时设置 <code>stream: true</code>，并确认所选模型在模型广场标注了流式能力；客户端应正确处理连接中断和未完成响应。</li></ul></section>
      <section className="docs-section" id="errors"><h2>错误处理</h2><div className="docs-table" role="table" aria-label="常见错误"><div role="row"><strong>HTTP 状态</strong><strong>建议</strong></div><div role="row"><span>400</span><span>检查模型别名、消息结构和参数类型。</span></div><div role="row"><span>401 / 403</span><span>检查 API Key 是否有效且具有调用权限。</span></div><div role="row"><span>429</span><span>降低并发，并按退避策略稍后重试。</span></div><div role="row"><span>5xx</span><span>记录请求时间与本地追踪信息，有限重试后降级处理。</span></div></div></section>
      <section className="docs-section" id="security"><h2>安全注意</h2><ul><li>API Key 只应保存在受控服务端环境；浏览器和移动端应调用你自己的后端。</li><li>不要在日志、错误页面、截图、URL 查询参数或客户端存储中记录完整 Key。</li><li>按应用和环境拆分 Key，发现泄露后立即吊销并轮换。</li><li>对外部输入设置长度、类型和内容边界，并为输出建立适合业务的安全检查。</li></ul></section>
    </DocsShell>
  );
}