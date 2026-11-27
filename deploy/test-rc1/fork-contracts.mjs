import assert from 'node:assert/strict';
import { appendFile, writeFile } from 'node:fs/promises';
import { execFileSync } from 'node:child_process';

const internal = { Authorization: `Bearer ${process.env.NEWAPI_MACHINE_CREDENTIAL}` };
const results = [];
const request = async (path, method = 'GET', data, headers = {}) => {
  const response = await fetch(`${process.env.NEWAPI_URL}${path}`, {
    method, headers: { ...headers, 'content-type': 'application/json' },
    body: data ? JSON.stringify(data) : undefined, signal: AbortSignal.timeout(12000),
  });
  const text = await response.text();
  let json; try { json = JSON.parse(text); } catch { json = null; }
  return { status: response.status, headers: response.headers, text, json };
};
const check = async (name, action) => {
  try { await action(); results.push({ name, status: 'PASS' }); }
  catch (error) { results.push({ name, status: 'BLOCKED', error: error.message }); throw error; }
};
let channelId;
let raw;
const mirror = (version, enabled, credential = 'synthetic-model-key') => ({
  contract_version: 'una-channel-mirror.v2', mapping_id: 'rc0-mapping', desired_version: version,
  channel_desired_version: version, ...(channelId ? { channel_id: channelId } : {}),
  model: 'deepseek-v4-flash', channel_name: 'rc0-fake', provider: 'cmcc',
  adapter_type: 'openai-compatible', base_url: 'http://fake:8080', settings: { group: 'default' },
  credential, upstream_model: 'deepseek-v4-flash', priority: 10, weight: 1, cost_ratio: '1.0000', enabled,
});
try {
  await check('fake-provider-boundary', async () => {
    assert.equal((await fetch('http://fake:8080/healthz')).status, 200);
    assert.equal((await fetch('http://fake:8080/v1/chat/completions', { method: 'POST', body: '{' })).status, 400);
  });
  await check('internal-auth-and-channel-mirror-replay', async () => {
    assert.equal((await request('/api/una/internal/channels', 'PUT', mirror(1, true))).status, 401);
    const initial = mirror(1, true);
    const applied = await request('/api/una/internal/channels', 'PUT', initial, internal);
    assert.equal(applied.status, 200);
    channelId = applied.json.channel_id;
    assert(Number.isInteger(channelId) && channelId > 0);
    const replay = await request('/api/una/internal/channels', 'PUT', initial, internal);
    assert.equal(replay.status, 200);
    assert.equal(replay.json.channel_id, channelId);
    assert(!replay.text.includes('synthetic-model-key'));
  });
  await check('provision-idempotency-conflict', async () => {
    const body = { owner_user_id: 1, name: 'rc0-inference', quota: 100000000, status: 1 };
    const headers = { ...internal, 'Idempotency-Key': 'rc0-inference' };
    const created = await request('/api/una/internal/tokens', 'POST', body, headers);
    assert.equal(created.status, 201);
    raw = created.json.raw_key;
    assert(raw.startsWith('sk-una-'));
    await appendFile('/runtime/raw-canaries', `${raw}\n`);
    assert.equal((await request('/api/una/internal/tokens', 'POST', body, headers)).json.raw_key, raw);
    assert.equal((await request('/api/una/internal/tokens', 'POST', { ...body, name: 'conflict' }, headers)).status, 409);
  });
  const chat = (content, stream = false) => request('/v1/chat/completions', 'POST', {
    model: 'deepseek-v4-flash', messages: [{ role: 'user', content }], stream,
    ...(stream ? { stream_options: { include_usage: true } } : {}),
  }, { Authorization: `Bearer ${raw}`, 'X-Request-Id': 'caller-correlation-only' });
  const ids = [];
  await check('nonstream-sse-and-local-request-id', async () => {
    for (const stream of [false, true]) {
      const response = await chat('ok', stream);
      if (response.status !== 200) {
        const code = String(response.json?.error?.code || response.json?.error?.type || 'unspecified').replace(/[^A-Za-z0-9_-]/g, '').slice(0, 80);
        const diagnostic = execFileSync('mysql', ['--skip-ssl','-h','mysql','-u','una','-N','-B','new_api','-e',
          "SELECT JSON_OBJECT('channel',id,'name',name,'status',status,'models',models,'group',`group`,'priority',priority,'weight',weight) FROM channels; SELECT JSON_OBJECT('channel',channel_id,'model',model,'enabled',enabled,'group',`group`,'priority',priority,'weight',weight) FROM abilities; SELECT JSON_OBJECT('user',id,'status',status,'group',`group`,'quota',quota) FROM users;"],
          {encoding:'utf8',env:{...process.env,MYSQL_PWD:process.env.MYSQL_PASSWORD},stdio:['ignore','pipe','pipe']});
        await writeFile('/runtime/fork-diagnostic.json', JSON.stringify({status:response.status,code,rows:diagnostic.trim().split('\n').filter(Boolean).map(JSON.parse)},null,2));
        assert.fail(`real fork inference HTTP ${response.status} code ${code}`);
      }
      const id = response.headers.get('x-oneapi-request-id');
      assert.match(id, /^[0-9]{23}[A-Za-z0-9]{16}$/);
      ids.push(id);
      if (stream) { assert(response.text.includes('data: [DONE]')); assert(response.text.includes('"prompt_tokens":15')); }
      else assert.equal(response.json.usage.total_tokens, 23);
    }
    assert.equal(new Set(ids).size, 2);
  });
  await check('billing-logs-request-id-usage-join', async () => {
    const now = Math.floor(Date.now() / 1000);
    const path = `/api/una/internal/logs?type=2&start_timestamp=${now - 300}&end_timestamp=${now + 300}&limit=100`;
    assert.equal((await request(path)).status, 401);
    let rows = [];
    for (let attempt = 0; attempt < 60; attempt++) {
      const logs = await request(path, 'GET', undefined, internal);
      assert.equal(logs.status, 200);
      assert(!logs.text.includes(raw));
      rows = logs.json.data;
      if (ids.every(id => rows.some(row => row.request_id === id))) break;
      await new Promise(resolve => setTimeout(resolve, 500));
    }
    for (const id of ids) {
      const row = rows.find(row => row.request_id === id);
      assert(row, 'missing matching local request_id');
      assert.equal(row.prompt_tokens, 15); assert.equal(row.completion_tokens, 8);
      assert.equal(row.channel_id, channelId);
    }
    assert.notEqual(rows.find(row => row.request_id === ids[0]).id, rows.find(row => row.request_id === ids[1]).id);
  });
  await check('channel-credential-version-disable-enable', async () => {
    assert.equal((await request('/api/una/internal/channels', 'PUT', mirror(2, false, 'synthetic-key-v2'), internal)).status, 200);
    assert.notEqual((await chat('disabled')).status, 200);
    assert.equal((await request('/api/una/internal/channels', 'PUT', mirror(3, true, 'synthetic-key-v3'), internal)).status, 200);
    assert.equal((await chat('restored')).status, 200);
  });
  await check('fake-upstream-errors', async () => {
    for (const prompt of ['429', '500', 'bad-json', 'timeout']) {
      const response = await chat(prompt);
      assert.notEqual(response.status, 200, prompt);
      assert(!response.text.includes(raw));
    }
  });
} finally {
  await writeFile('/runtime/fork-results.json', JSON.stringify(results, null, 2));
}
