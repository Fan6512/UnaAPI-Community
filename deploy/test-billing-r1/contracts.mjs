import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import { readFileSync, writeFileSync, appendFileSync } from 'node:fs';

// Only disposable synthetic fixtures. No payment, production connection or billing implementation is supplied here.
const statePath = '/runtime/billing-state.json';
const reportPath = '/runtime/billing-results.json';
const phase = process.argv[2];
const db = (query, database = 'unaapi') => {
  try {
    return execFileSync('mysql', ['--skip-ssl', '-h', process.env.MYSQL_HOST || 'mysql', '-u', 'una', '-N', '-B', database, '-e', query], {
      encoding: 'utf8', env: { ...process.env, MYSQL_PWD: process.env.MYSQL_PASSWORD }, stdio: ['ignore', 'pipe', 'pipe'],
    }).trim();
  } catch { throw new Error('synthetic SQL operation failed; raw SQL error withheld'); }
};
const quote = value => `'${String(value).replaceAll('\\', '\\\\').replaceAll("'", "''")}'`;
const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
const wait = async (label, check) => {
  for (let i = 0; i < 180; i++) { if (await check()) return; await sleep(500); }
  throw new Error(`${label} did not converge within 90 seconds`);
};
const request = async (base, path, method = 'GET', body, auth) => {
  const response = await fetch(`${base}${path}`, {
    method, headers: { 'content-type': 'application/json', ...(auth ? { authorization: `Bearer ${auth}` } : {}) },
    body: body === undefined ? undefined : JSON.stringify(body), signal: AbortSignal.timeout(15000),
  });
  const text = await response.text();
  let json; try { json = JSON.parse(text); } catch { json = null; }
  return { status: response.status, headers: response.headers, text, json };
};
const auth = () => readFileSync('/runtime/access-token', 'utf8').trim();
const business = (path, method, body) => request(process.env.BUSINESS_URL, path, method, body, auth());
const internal = (path, method, body) => request(process.env.NEWAPI_URL, path, method, body, process.env.NEWAPI_MACHINE_CREDENTIAL);
const load = () => JSON.parse(readFileSync(statePath, 'utf8'));
const save = state => writeFileSync(statePath, JSON.stringify(state), { mode: 0o600 });
const result = (name, detail = {}) => {
  let results = []; try { results = JSON.parse(readFileSync(reportPath, 'utf8')); } catch {}
  results.push({ name, status: 'PASS', ...detail });
  writeFileSync(reportPath, JSON.stringify(results, null, 2));
};
const ids = state => state.logs.map(log => quote(log.id)).join(',');
const parseUnits = (text, digits) => {
  assert.match(text, /^-?\d+(\.\d+)?$/);
  const negative = text.startsWith('-');
  const [whole, fraction = ''] = text.replace(/^-/, '').split('.');
  assert(fraction.length <= digits);
  return (negative ? -1n : 1n) * BigInt(whole + fraction.padEnd(digits, '0'));
};
const decimal = (units, digits) => `${units < 0n ? '-' : ''}${(units < 0n ? -units : units) / 10n ** BigInt(digits)}.${((units < 0n ? -units : units) % 10n ** BigInt(digits)).toString().padStart(digits, '0')}`;
// Independent oracle: exact rational arithmetic on the published fixture prices, no imported product billing helper.
const halfUp = (numerator, denominator) => (2n * numerator + denominator) / (2n * denominator);
const oracle = row => {
  const cached = BigInt(row.cached_prompt_tokens || 0);
  return halfUp((BigInt(row.prompt_tokens) - cached) * 2000000n, 1000000n)
    + halfUp(cached * 2000000n, 1000000n)
    + halfUp(BigInt(row.completion_tokens) * 4000000n, 1000000n);
};
assert.equal(oracle({ prompt_tokens: 15, completion_tokens: 8 }), 62n);
assert.equal(halfUp(62n, 100n), 1n);
assert.equal(halfUp(49n, 100n), 0n); assert.equal(halfUp(50n, 100n), 1n);
const wallet = state => db(`SELECT CAST(balance AS CHAR) FROM wallets WHERE user_id=${quote(state.user)}`);
const requestRows = state => db(`SELECT JSON_OBJECT('id',id,'source',newapi_log_id,'token',newapi_token_id,'user',user_id,'key',api_key_id,'channel',channel_id,'cost',CAST(cost AS CHAR),'input',CAST(input_price_snapshot AS CHAR),'output',CAST(output_price_snapshot AS CHAR),'billed',is_billed,'upstream',CAST(upstream_cost AS CHAR),'margin',CAST(gross_margin AS CHAR)) FROM request_logs WHERE newapi_log_id IN (${ids(state)}) ORDER BY newapi_log_id`).split('\n').filter(Boolean).map(JSON.parse);
const chat = async (state, label, stream = false) => {
  const raw = readFileSync('/runtime/billing-raw-key', 'utf8');
  const response = await request(process.env.NEWAPI_URL, '/v1/chat/completions', 'POST', {
    model: 'deepseek-v4-flash', messages: [{ role: 'user', content: label }], stream,
    ...(stream ? { stream_options: { include_usage: true } } : {}),
  }, raw);
  assert.equal(response.status, 200, 'real key inference failed');
  const requestID = response.headers.get('x-oneapi-request-id');
  assert.match(requestID, /^[0-9]{23}[A-Za-z0-9]{16}$/);
  if (stream) assert(response.text.includes('data: [DONE]'));
  else assert.equal(response.json.usage.total_tokens, 23);
  let found;
  await wait('authoritative source log', async () => {
    const now = Math.floor(Date.now() / 1000);
    const response = await internal(`/api/una/internal/logs?type=2&start_timestamp=${now - 1800}&end_timestamp=${now + 10}&limit=1000`);
    assert.equal(response.status, 200);
    found = response.json.data.find(row => row.request_id === requestID);
    return !!found;
  });
  assert.equal(String(found.token_id), state.token);
  assert.equal(Number(found.channel_id), state.channel);
  assert.equal(found.prompt_tokens, 15); assert.equal(found.completion_tokens, 8);
  assert(!state.logs.some(row => row.id === String(found.id)), 'each inference must have a distinct authoritative log ID');
  state.logs.push({ ...found, id: String(found.id), label }); save(state);
  return found;
};
const fund = (state, amount, label) => {
  // Explicit synthetic initial/follow-up activity allocation, with matching audit ledger; never a real recharge.
  db(`START TRANSACTION; UPDATE wallets SET balance=balance+${amount},version=version+1 WHERE user_id=${quote(state.user)};
    INSERT INTO transactions(id,user_id,wallet_id,transaction_no,type,balance_scope,amount,balance_after,funding_source)
    SELECT LOWER(REPLACE(UUID(),'-','')),user_id,id,${quote(`synthetic:${label}`)},'adjust','available',${amount},balance,'admin_adjustment' FROM wallets WHERE user_id=${quote(state.user)}; COMMIT;`);
};
const assertSettled = state => {
  const rows = requestRows(state); assert.equal(rows.length, state.logs.length);
  let total = 0n;
  for (const row of rows) {
    const raw = state.logs.find(log => log.id === row.source);
    const micro = oracle(raw); const charge = halfUp(micro, 100n); total += charge;
    assert.equal(row.user, state.user); assert.equal(row.key, state.key); assert.equal(row.token, state.token);
    assert.equal(Number(row.channel), state.channel); assert.equal(row.billed, 1);
    assert.equal(parseUnits(row.cost, 6), micro); assert.equal(row.input, '2.000000'); assert.equal(row.output, '4.000000');
    const upstream = halfUp(BigInt(raw.prompt_tokens) * 1000000n, 1000000n) + halfUp(BigInt(raw.completion_tokens) * 2000000n, 1000000n);
    assert.equal(parseUnits(row.upstream, 6), upstream); assert.equal(parseUnits(row.margin, 6), micro - upstream);
    const ledger = db(`SELECT CONCAT(CAST(amount AS CHAR),'|',related_log_id,'|',type,'|',CAST(JSON_UNQUOTE(JSON_EXTRACT(sources,'$.activity')) AS CHAR)) FROM transactions WHERE transaction_no=${quote(`bill:${raw.id}`)}`).split('|');
    assert.equal(ledger[0], decimal(-charge, 4)); assert.equal(ledger[1], row.id); assert.equal(ledger[2], 'consume');
    assert.equal(parseUnits(ledger[3], 4), charge);
    assert.equal(db(`SELECT COUNT(*) FROM transactions WHERE related_log_id=${quote(row.id)} AND type='consume'`), '1');
    if (raw.id === state.partialID && state.partialLedger) assert.equal(db(`SELECT CONCAT(id,'|',CAST(amount AS CHAR)) FROM transactions WHERE transaction_no=${quote(`bill:${raw.id}`)}`), state.partialLedger);
  }
  const credits = parseUnits(db(`SELECT CAST(COALESCE(SUM(amount),0) AS CHAR) FROM transactions WHERE user_id=${quote(state.user)} AND type='adjust'`), 4);
  assert.equal(parseUnits(wallet(state), 4), credits - total);
  const ledgerTotal = parseUnits(db(`SELECT CAST(COALESCE(SUM(amount),0) AS CHAR) FROM transactions WHERE user_id=${quote(state.user)}`), 4);
  assert.equal(ledgerTotal, parseUnits(wallet(state), 4));
  return { authoritativeLogIDs: state.logs.map(row => row.id), requestCount: rows.length, totalDebit: decimal(total, 4), wallet: wallet(state), rows };
};

try {
  switch (phase) {
    case 'seed': {
      const state = { logs: [], user: db("SELECT id FROM users WHERE email='batch-e-poc@una.invalid'") };
      assert.match(state.user, /^[a-f0-9]{32}$/);
      const mirror = await internal('/api/una/internal/channels', 'PUT', {
        contract_version: 'una-channel-mirror.v2', mapping_id: 'billing-r1-direct-fixture', desired_version: 1, channel_desired_version: 1,
        model: 'deepseek-v4-flash', channel_name: 'billing-r1-fake', provider: 'cmcc', adapter_type: 'openai-compatible',
        base_url: 'http://fake:8080', settings: { group: 'default' }, credential: 'synthetic-billing-key',
        upstream_model: 'deepseek-v4-flash', priority: 100, weight: 1, cost_ratio: '1.0000', enabled: true,
      });
      assert.equal(mirror.status, 200); state.channel = mirror.json.channel_id;
      db(`INSERT INTO model_pricing(id,model,display_name,provider,type,pricing_unit,input_price,output_price,cost_input_price,cost_output_price,cost_cache_hit_ratio,v1_status,serving) VALUES(REPEAT('1',32),'deepseek-v4-flash','Synthetic Billing','cmcc','text','per_token',2,4,1,2,1,'enabled',TRUE);
        INSERT INTO model_capabilities(id,model,max_context,supports_streaming) VALUES(REPEAT('2',32),'deepseek-v4-flash',8192,TRUE);
        INSERT INTO channel_mappings(id,model,channel_name,newapi_channel_id,upstream_model) VALUES(REPEAT('3',32),'deepseek-v4-flash','billing-r1-fake',${state.channel},'deepseek-v4-flash');`);
      const created = await business('/api/v1/api-keys', 'POST', { name: 'Synthetic Billing R1' });
      assert.equal(created.status, 202); state.key = created.json.api_key_id;
      await wait('real Business API key delivery', async () => {
        const response = await business(`/api/v1/api-keys/${state.key}`);
        return response.status === 200 && response.json.api_key.status === 'active' && response.json.api_key.delivery_status === 'ready';
      });
      const delivered = await business(`/api/v1/api-keys/${state.key}/secret/consume`, 'POST', {});
      assert.equal(delivered.status, 200); assert(delivered.json.key.startsWith('sk-una-'));
      writeFileSync('/runtime/billing-raw-key', delivered.json.key, { mode: 0o600 }); appendFileSync('/runtime/raw-canaries', `${delivered.json.key}\n`);
      state.token = db(`SELECT newapi_token_id FROM api_keys WHERE id=${quote(state.key)}`);
      fund(state, '1.0000', 'billing-initial-activity'); save(state);
      result('real-business-key-and-synthetic-fixture', { channelProvision: 'real internal endpoint; synthetic catalog/mapping; ordinary mirror replay remains independently BLOCKED' }); break;
    }
    case 'requests': {
      const state = load(); await chat(state, 'same-request'); await chat(state, 'same-request'); await chat(state, 'different-request', true);
      result('real-key-nonstream-sse-distinct-source-logs', { sourceLogIDs: state.logs.map(row => row.id) }); break;
    }
    case 'ingested': {
      const state = load(); await wait('ingest persisted all source IDs', () => requestRows(state).length === state.logs.length);
      assert(requestRows(state).every(row => row.billed === 0), 'settlement must remain stopped until ingest assertion');
      for (const row of requestRows(state)) assert.equal(parseUnits(row.cost, 6), oracle(state.logs.find(log => log.id === row.source)));
      result('ingest-price-snapshot-independent-oracle', { rows: requestRows(state) }); break;
    }
    case 'partial-arm': {
      const state = load(); state.partialID = state.logs[0].id; save(state);
      // Bound one synthetic row lock to 70s: wallet commits independently, MarkBilled then blocks.
      const lock = spawn('mysql', ['--skip-ssl', '-h', process.env.MYSQL_HOST || 'mysql', '-u', 'una', '-N', '-B', 'unaapi', '-e',
        `START TRANSACTION; SELECT id FROM request_logs WHERE newapi_log_id=${quote(state.partialID)} FOR UPDATE; SELECT GET_LOCK('billing-r1-partial',0); DO SLEEP(70); COMMIT;`],
      { env: { ...process.env, MYSQL_PWD: process.env.MYSQL_PASSWORD }, stdio: 'ignore', detached: true });
      lock.unref();
      await wait('bounded synthetic row lock', () => Number(db("SELECT COALESCE(IS_USED_LOCK('billing-r1-partial'),0)")) > 0);
      result('partial-window-lock-armed', { injected: true, maximumSeconds: 70 }); break;
    }
    case 'partial-observed': {
      const state = load();
      await wait('wallet committed before MarkBilled', () => db(`SELECT COUNT(*) FROM transactions WHERE transaction_no=${quote(`bill:${state.partialID}`)}`) === '1'
        && db(`SELECT is_billed FROM request_logs WHERE newapi_log_id=${quote(state.partialID)}`) === '0');
      state.partialLedger = db(`SELECT CONCAT(id,'|',CAST(amount AS CHAR)) FROM transactions WHERE transaction_no=${quote(`bill:${state.partialID}`)}`); save(state);
      result('actual-wallet-commit-before-billed-observed', { authoritativeLogID: state.partialID }); break;
    }
    case 'partial-release': {
      const state = load();
      assert.equal(db(`SELECT is_billed FROM request_logs WHERE newapi_log_id=${quote(state.partialID)}`), '0');
      const connection = Number(db("SELECT COALESCE(IS_USED_LOCK('billing-r1-partial'),0)"));
      assert(connection > 0); db(`KILL CONNECTION ${connection}`);
      assert.equal(db(`SELECT CONCAT(id,'|',CAST(amount AS CHAR)) FROM transactions WHERE transaction_no=${quote(`bill:${state.partialID}`)}`), state.partialLedger);
      result('partial-window-released-after-external-SIGKILL'); break;
    }
    case 'settled': case 'replay': case 'anomaly-recovered': {
      const state = load();
      if (phase === 'replay') {
        const before = db("SELECT CONCAT(watermark_id,'|',last_success_at) FROM billing_ingest_state WHERE source='newapi'");
        await sleep(3500);
        await wait('actual ingest overlap poll', () => db("SELECT CONCAT(watermark_id,'|',last_success_at) FROM billing_ingest_state WHERE source='newapi'") !== before);
      }
      await wait('settlement billed facts', () => requestRows(state).length === state.logs.length && requestRows(state).every(row => row.billed === 1));
      result(phase, assertSettled(state)); break;
    }
    case 'more-requests': {
      const state = load(); await chat(state, 'after-worker-restart'); result('additional-real-source-log'); break;
    }
    case 'anomaly-holds': {
      // Ingest active; settlement stopped. Restore each synthetic fault only after its durable HOLD is proven.
      const state = load();
      for (const reason of ['unattributed', 'pricing_missing', 'channel_missing']) {
        if (reason === 'unattributed') db(`UPDATE api_keys SET newapi_token_id=NULL WHERE id=${quote(state.key)}`);
        if (reason === 'pricing_missing') db("UPDATE model_pricing SET cost_input_price=NULL WHERE model='deepseek-v4-flash'");
        if (reason === 'channel_missing') db("UPDATE channel_mappings SET newapi_channel_id=999999 WHERE id=REPEAT('3',32)");
        const row = await chat(state, `injected-${reason}`);
        await wait(`${reason} HOLD`, () => db(`SELECT reason_code FROM billing_ingest_hold WHERE newapi_log_id=${quote(row.id)} AND resolved_at IS NULL`) === reason);
        assert.equal(db(`SELECT COUNT(*) FROM request_logs WHERE newapi_log_id=${quote(row.id)}`), '0');
        assert.equal(db(`SELECT COUNT(*) FROM transactions WHERE transaction_no=${quote(`bill:${row.id}`)}`), '0');
        if (reason === 'unattributed') db(`UPDATE api_keys SET newapi_token_id=${quote(state.token)} WHERE id=${quote(state.key)}`);
        if (reason === 'pricing_missing') db("UPDATE model_pricing SET cost_input_price=1 WHERE model='deepseek-v4-flash'");
        if (reason === 'channel_missing') db(`UPDATE channel_mappings SET newapi_channel_id=${state.channel} WHERE id=REPEAT('3',32)`);
        await wait('restored HOLD resolution', () => db(`SELECT COUNT(*) FROM request_logs WHERE newapi_log_id=${quote(row.id)}`) === '1');
        assert.equal(db(`SELECT COUNT(*) FROM billing_ingest_hold WHERE newapi_log_id=${quote(row.id)} AND resolved_at IS NOT NULL AND dead_lettered_at IS NULL`), '1');
        result(`synthetic-${reason}-HOLD-and-recovery`, { authoritativeLogID: row.id, injected: true });
      }
      break;
    }
    case 'anomaly-insufficient': {
      const state = load(); state.beforeInsufficient = wallet(state);
      const row = await chat(state, 'synthetic-insufficient'); state.insufficientID = row.id;
      await wait('insufficient log ingested', () => db(`SELECT COUNT(*) FROM request_logs WHERE newapi_log_id=${quote(row.id)}`) === '1');
      // Force one disposable account to zero with a separately audited adjustment; retain every existing ledger row.
      fund(state, `-${state.beforeInsufficient}`, 'billing-insufficient-injection'); save(state); result('insufficient-fault-injected', { injected: true }); break;
    }
    case 'anomaly-insufficient-check': {
      const state = load(); await sleep(4000);
      assert.equal(wallet(state), '0.0000');
      assert.equal(db(`SELECT is_billed FROM request_logs WHERE newapi_log_id=${quote(state.insufficientID)}`), '0');
      assert.equal(db(`SELECT COUNT(*) FROM transactions WHERE transaction_no=${quote(`bill:${state.insufficientID}`)}`), '0');
      result('insufficient-remains-unbilled-no-overdraft'); break;
    }
    case 'anomaly-fund': {
      const state = load(); fund(state, state.beforeInsufficient, 'billing-insufficient-restoration'); result('synthetic-activity-restored'); break;
    }
    case 'anomaly-inconsistent': {
      const state = load(); const rows = requestRows(state); const row = rows[0]; state.corruptID = row.id; state.billedCorruptID = rows[1].id;
      // Explicit reversible synthetic corruption; stop settlement before this phase. No historical data deleted.
      db(`UPDATE request_logs SET gross_margin=gross_margin+0.000100 WHERE id=${quote(row.id)}; UPDATE request_logs SET is_billed=FALSE WHERE id=${quote(state.billedCorruptID)}`);
      state.auditFloor = Number(db('SELECT COALESCE(MAX(id),0) FROM audit_logs')); save(state);
      result('synthetic-margin-inconsistency-injected', { requestLogID: row.id, injected: true }); break;
    }
    case 'anomaly-reconciled': {
      const state = load();
      await wait('actual reconciliation finding', () => Number(db(`SELECT COUNT(*) FROM audit_logs WHERE id>${state.auditFloor} AND action='billing.reconciliation.finding' AND resource_id=${quote(state.corruptID)} AND JSON_UNQUOTE(JSON_EXTRACT(after_json,'$.code'))='gross_margin_mismatch'`)) > 0);
      assert.equal(db(`SELECT COUNT(*) FROM request_logs WHERE id=${quote(state.corruptID)} AND ABS(gross_margin-(cost-upstream_cost))>0.000001`), '1', 'reconciliation must not auto-repair');
      const finding = db(`SELECT after_json FROM audit_logs WHERE id>${state.auditFloor} AND action='billing.reconciliation.finding' AND resource_id=${quote(state.corruptID)} AND JSON_UNQUOTE(JSON_EXTRACT(after_json,'$.code'))='gross_margin_mismatch' LIMIT 1`);
      result('actual-reconciliation-detects-margin-corruption-no-auto-repair', { finding: JSON.parse(finding) });
      await wait('wallet ledger/billed flag inconsistency finding', () => Number(db(`SELECT COUNT(*) FROM audit_logs WHERE id>${state.auditFloor} AND action='billing.reconciliation.finding' AND resource_id=${quote(state.billedCorruptID)} AND JSON_UNQUOTE(JSON_EXTRACT(after_json,'$.code'))='wallet_transaction_without_billed_flag'`)) > 0);
      assert.equal(db(`SELECT is_billed FROM request_logs WHERE id=${quote(state.billedCorruptID)}`), '0', 'reconciliation must not repair billed flags');
      result('actual-reconciliation-detects-ledger-state-corruption-no-auto-repair', { requestLogID: state.billedCorruptID, injected: true });
      db(`UPDATE request_logs SET gross_margin=gross_margin-0.000100 WHERE id=${quote(state.corruptID)}; UPDATE request_logs SET is_billed=TRUE WHERE id=${quote(state.billedCorruptID)}`); break;
    }
    case 'final': {
      const state = load(); result('final-ledger-wallet-source-conservation', assertSettled(state));
      let rejected = false;
      try {
        execFileSync('mysql', ['--skip-ssl', '-h', process.env.MYSQL_HOST || 'mysql', '-u', 'una', '-N', '-B', 'unaapi', '-e',
          `INSERT INTO request_logs(id,newapi_log_id,user_id,api_key_id,model,request_type) VALUES(REPEAT('9',32),${quote(state.logs[0].id)},${quote(state.user)},${quote(state.key)},'deepseek-v4-flash','chat')`],
        { env: { ...process.env, MYSQL_PWD: process.env.MYSQL_PASSWORD }, stdio: ['ignore', 'pipe', 'pipe'] });
      } catch (error) { rejected = /ERROR 1062/.test(String(error.stderr)) && /uk_request_logs_newapi_log/.test(String(error.stderr)); }
      assert(rejected, 'authoritative source ID unique constraint must reject duplicate synthetic insertion');
      result('duplicate-source-log-unique-constraint-rejection', { injected: true }); break;
    }
    default: throw new Error(`unknown billing phase ${phase}`);
  }
} catch (error) {
  let results = []; try { results = JSON.parse(readFileSync(reportPath, 'utf8')); } catch {}
  results.push({ name: phase, status: 'BLOCKED', error: error.message }); writeFileSync(reportPath, JSON.stringify(results, null, 2)); throw error;
}
