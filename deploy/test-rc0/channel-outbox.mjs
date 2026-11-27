import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { createCipheriv, randomBytes } from 'node:crypto';
import { readFileSync, writeFileSync } from 'node:fs';

// 仅合成 fixture；通过实际 Worker 解密/投递/确认，不放松 Admin SSRF 或伪造同步成功。
const channel = 'a'.repeat(32), mapping = 'b'.repeat(32), event = 'c'.repeat(32), replay = 'd'.repeat(32);
const sql = (database, query) => {
  try { return execFileSync('mysql', ['--skip-ssl', '-h', 'mysql', '-u', 'una', '-N', '-B', database, '-e', query],
    { encoding: 'utf8', env: { ...process.env, MYSQL_PWD: process.env.MYSQL_PASSWORD }, stdio: ['ignore', 'pipe', 'pipe'] }).trim(); }
  catch { throw new Error('synthetic fixture SQL failed; raw details withheld'); }
};
const wait = async (id, expected) => {
  for (let i = 0; i < 160; i++) {
    const state = sql('unaapi', `SELECT status FROM outbox_events WHERE id='${id}'`);
    if (state === expected) return;
    if (state === 'dead_letter') throw new Error(`channel outbox reached dead_letter instead of ${expected}`);
    await new Promise(resolve => setTimeout(resolve, 500));
  }
  throw new Error(`channel outbox did not reach ${expected}`);
};
switch (process.argv[2]) {
  case 'seed': {
    const keyring = JSON.parse(readFileSync('/run/test-channel-keyring.json', 'utf8'));
    const nonce = randomBytes(12);
    const cipher = createCipheriv('aes-256-gcm', Buffer.from(keyring.keys[keyring.current_version], 'base64'), nonce);
    cipher.setAAD(Buffer.from(`una:channel-credential:${channel}`));
    const ciphertext = Buffer.concat([cipher.update('synthetic-worker-key'), cipher.final(), cipher.getAuthTag()]);
    const envelope = JSON.stringify({ kek_version: keyring.current_version, nonce: nonce.toString('base64'), ciphertext: ciphertext.toString('base64') });
    sql('unaapi', `START TRANSACTION;
      INSERT INTO model_pricing(id,model,display_name,provider,type,pricing_unit,input_price,output_price,serving) VALUES('${'e'.repeat(32)}','rc0-worker-model','Synthetic','cmcc','text','per_token',1,1,TRUE);
      INSERT INTO upstream_channels(id,name,provider,adapter_type,base_url,settings) VALUES('${channel}','rc0-worker-channel','cmcc','openai-compatible','http://fake:8080','{}');
      INSERT INTO channel_credentials(channel_id,secret_envelope,secret_kek_version,secret_fingerprint,version) VALUES('${channel}','${envelope}','${keyring.current_version}','${'f'.repeat(64)}',1);
      INSERT INTO channel_mappings(id,channel_id,model,channel_name,upstream_model) VALUES('${mapping}','${channel}','rc0-worker-model','rc0-worker-channel','deepseek-v4-flash');
      INSERT INTO outbox_events(id,aggregate_type,aggregate_id,event_type,payload,available_at) VALUES('${event}','channel_mapping','${mapping}','billing.channel_mirror.requested','{"mapping_id":"${mapping}","desired_version":1}',NOW());
      COMMIT;`);
    await wait(event, 'retry');
    assert.equal(sql('unaapi', `SELECT COUNT(*) FROM channel_mappings WHERE id='${mapping}' AND synced_version IS NULL`), '1');
    break;
  }
  case 'verify': {
    await wait(event, 'completed');
    assert(Number(sql('unaapi', `SELECT attempts FROM outbox_events WHERE id='${event}'`)) >= 2);
    const channelID = sql('unaapi', `SELECT newapi_channel_id FROM channel_mappings WHERE id='${mapping}' AND synced_version=1`);
    assert.match(channelID, /^[1-9][0-9]*$/);
    assert.equal(sql('unaapi', `SELECT synced_version FROM upstream_channels WHERE id='${channel}'`), '1');
    const before = sql('new_api', "SELECT COUNT(*) FROM channels WHERE name='rc0-worker-channel'");
    assert.equal(before, '1');
    sql('unaapi', `INSERT INTO outbox_events(id,aggregate_type,aggregate_id,event_type,payload,available_at) SELECT '${replay}',aggregate_type,aggregate_id,event_type,payload,NOW() FROM outbox_events WHERE id='${event}'`);
    await wait(replay, 'completed');
    assert.equal(sql('new_api', "SELECT COUNT(*) FROM channels WHERE name='rc0-worker-channel'"), before);
    assert.equal(sql('unaapi', `SELECT newapi_channel_id FROM channel_mappings WHERE id='${mapping}'`), channelID);
    writeFileSync('/runtime/channel-outbox.json', JSON.stringify({ status: 'PASS', newapi_outage_retry: true, real_worker_sync: true, replay_one_channel: true, producer: 'synthetic SQL fixture; Admin route not covered' }));
    break;
  }
  default: throw new Error('expected seed or verify');
}
