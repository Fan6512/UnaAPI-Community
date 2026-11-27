import assert from 'node:assert/strict';

// Performance middleware precedes TokenAuth in the fixed fork. An unauthenticated
// 401 proves the CPU gate is clear without creating usage or a wallet charge.
for (let attempt = 1; attempt <= 24; attempt++) {
  const response = await fetch(`${process.env.NEWAPI_URL}/v1/chat/completions`, {
    method: 'POST', headers: { 'content-type': 'application/json' }, body: '{}', signal: AbortSignal.timeout(5000),
  });
  if (response.status === 401) {
    console.log(JSON.stringify({ performance_readiness: 'PASS', attempts: attempt, status: 401, authenticated_requests: 0 }));
    break;
  }
  const body = await response.json();
  assert.equal(response.status, 503, 'unexpected unauthenticated readiness status');
  assert.equal(body.error?.code, 'system_cpu_overloaded', 'unexpected readiness rejection');
  console.log(JSON.stringify({ performance_readiness: 'WAIT', attempt, status: 503, code: 'system_cpu_overloaded' }));
  assert(attempt < 24, 'CPU guard did not clear within bounded readiness window');
  await new Promise(resolve => setTimeout(resolve, 5000));
}
