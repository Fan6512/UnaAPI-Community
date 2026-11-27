import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { writeFileSync } from 'node:fs';

// Same outage -> sync -> historical event duplicate as RC0. Formal repository
// producers register R4 ready state; Admin HTTP/MFA/SSRF are separate acceptance.
const channel = 'a'.repeat(32), mapping = 'b'.repeat(32), replay = 'd'.repeat(32);
const sql = (database, query) => {
  try { return execFileSync('mysql', ['--skip-ssl', '-h', 'mysql', '-u', 'una', '-N', '-B', database, '-e', query],
    { encoding: 'utf8', env: { ...process.env, MYSQL_PWD: process.env.MYSQL_PASSWORD }, stdio: ['ignore', 'pipe', 'pipe'] }).trim(); }
  catch { throw new Error('synthetic fixture SQL failed; raw details withheld'); }
};
const originalEvent = () => {
  const id = sql('unaapi', `SELECT id FROM outbox_events WHERE aggregate_id='${mapping}' AND event_type='billing.channel_mirror.requested' AND id<>'${replay}'`);
  assert.match(id, /^[a-f0-9]{32}$/);
  return id;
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
    try {
      execFileSync('/runtime/channel-fixture', [], { env: { ...process.env, TEST_RC1_FIXTURE: '1' }, stdio: ['ignore', 'pipe', 'pipe'] });
    } catch { throw new Error('synthetic channel producer fixture failed; raw details withheld'); }
    assert.equal(sql('unaapi', `SELECT classification FROM channel_mirror_state WHERE channel_id='${channel}'`), 'ready');
    const event = originalEvent();
    await wait(event, 'retry');
    assert.equal(sql('unaapi', `SELECT COUNT(*) FROM channel_mappings WHERE id='${mapping}' AND synced_version IS NULL AND confirmed_mirror_operation_id IS NULL`), '1');
    assert.equal(sql('unaapi', `SELECT COUNT(*) FROM channel_mirror_operations WHERE channel_id='${channel}' AND status='pending'`), '1');
    break;
  }
  case 'verify': {
    const event = originalEvent();
    await wait(event, 'completed');
    assert(Number(sql('unaapi', `SELECT attempts FROM outbox_events WHERE id='${event}'`)) >= 2);
    const channelID = sql('unaapi', `SELECT newapi_channel_id FROM channel_mappings WHERE id='${mapping}' AND synced_version=1 AND confirmed_mirror_operation_id IS NOT NULL`);
    assert.match(channelID, /^[1-9][0-9]*$/);
    assert.equal(sql('unaapi', `SELECT synced_version FROM upstream_channels WHERE id='${channel}'`), '1');
    const before = sql('new_api', "SELECT COUNT(*) FROM channels WHERE name='rc0-worker-channel'");
    assert.equal(before, '1');
    const operation = sql('unaapi', `SELECT confirmed_mirror_operation_id FROM channel_mappings WHERE id='${mapping}'`);
    assert.match(operation, /^[a-f0-9]{32}$/);
    assert.equal(sql('unaapi', `SELECT COUNT(*) FROM channel_mirror_operations WHERE channel_id='${channel}' AND status='applied'`), '1');
    sql('unaapi', `INSERT INTO outbox_events(id,aggregate_type,aggregate_id,event_type,payload,available_at) SELECT '${replay}',aggregate_type,aggregate_id,event_type,payload,NOW() FROM outbox_events WHERE id='${event}'`);
    await wait(replay, 'completed');
    assert.equal(sql('new_api', "SELECT COUNT(*) FROM channels WHERE name='rc0-worker-channel'"), before);
    assert.equal(sql('unaapi', `SELECT newapi_channel_id FROM channel_mappings WHERE id='${mapping}'`), channelID);
    assert.equal(sql('unaapi', `SELECT confirmed_mirror_operation_id FROM channel_mappings WHERE id='${mapping}'`), operation);
    assert.equal(sql('unaapi', `SELECT COUNT(*) FROM channel_mirror_operations WHERE channel_id='${channel}'`), '1');
    assert.equal(sql('unaapi', "SELECT COUNT(*) FROM outbox_events WHERE status='dead_letter'"), '0');
    writeFileSync('/runtime/channel-outbox.json', JSON.stringify({ status: 'PASS', newapi_outage_retry: true, real_worker_sync: true, replay_one_channel: true, replay_same_operation: true, zero_dead_letters: true, producer: 'formal ApplyChannelMutation(create) and ApplyMappingMutation repositories; Admin HTTP/MFA/SSRF not covered' }));
    break;
  }
  default: throw new Error('expected seed or verify');
}
