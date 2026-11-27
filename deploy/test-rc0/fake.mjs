import { createServer } from 'node:http';

// 只产生合成响应，无出站调用；不记录正文、凭据或请求头。
createServer(async (req, res) => {
  const json = (status, body) => {
    res.writeHead(status, { 'content-type': 'application/json' });
    res.end(JSON.stringify(body));
  };
  if (req.url === '/healthz') return json(200, { ok: true });
  if (req.url === '/v1/models') return json(200, { object: 'list', data: [{ id: 'deepseek-v4-flash', object: 'model' }] });
  if (req.method !== 'POST' || req.url !== '/v1/chat/completions') return json(404, {});
  try {
    let body = '';
    for await (const chunk of req) {
      body += chunk;
      if (Buffer.byteLength(body) > 65536) return json(413, {});
    }
    const request = JSON.parse(body);
    const prompt = request.messages?.[0]?.content;
    if (prompt === 'timeout') await new Promise(resolve => setTimeout(resolve, 5000));
    if (prompt === '429' || prompt === '500') return json(Number(prompt), { error: { message: 'synthetic failure', type: 'upstream_error' } });
    if (prompt === 'bad-json') { res.writeHead(200).end('{'); return; }
    const common = { id: 'synthetic-rc0', model: request.model };
    const usage = { prompt_tokens: 15, completion_tokens: 8, total_tokens: 23 };
    if (request.stream) {
      res.writeHead(200, { 'content-type': 'text/event-stream', 'X-Oneapi-Request-Id': 'synthetic-upstream-id' });
      res.write(`data: ${JSON.stringify({ ...common, object: 'chat.completion.chunk', choices: [{ index: 0, delta: { content: 'ok' }, finish_reason: null }] })}\n\n`);
      res.write(`data: ${JSON.stringify({ ...common, object: 'chat.completion.chunk', choices: [{ index: 0, delta: {}, finish_reason: 'stop' }], usage })}\n\n`);
      res.end('data: [DONE]\n\n');
    } else {
      res.setHeader('X-Oneapi-Request-Id', 'synthetic-upstream-id');
      json(200, { ...common, object: 'chat.completion', choices: [{ index: 0, message: { role: 'assistant', content: 'ok' }, finish_reason: 'stop' }], usage });
    }
  } catch { if (!res.headersSent) json(400, { error: 'invalid synthetic request' }); else res.end(); }
}).listen(8080, '0.0.0.0');
