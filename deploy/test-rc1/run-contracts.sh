#!/usr/bin/env bash
set -euo pipefail
phase api-key-core-contracts
compose exec -T runner contract-test core > "$state/private/keys-core.log" 2>&1
phase original-channel-replay-under-r4
compose stop newapi > "$state/private/rc1-channel.log" 2>&1
compose exec -T runner node /rc1-tests/channel-outbox.mjs seed >> "$state/private/rc1-channel.log" 2>&1
compose start newapi >> "$state/private/rc1-channel.log" 2>&1
compose exec -T runner node /rc1-tests/channel-outbox.mjs verify >> "$state/private/rc1-channel.log" 2>&1
phase fixed-fork-nonstream-sse
compose exec -T runner node /rc1-tests/relay-ready.mjs > "$state/private/relay-readiness.log" 2>&1
fork_failed=0
if ! compose exec -T runner node /rc1-tests/fork-contracts.mjs > "$state/private/fork.log" 2>&1; then fork_failed=1; fi
# Other contract traffic is retained, but cannot pollute this isolated Billing attribution fixture.
# Billing's own source rows are checked individually; unknown unrelated tokens follow formal HOLD rules.
compose exec -T runner node /rc1-tests/relay-ready.mjs >> "$state/private/relay-readiness.log" 2>&1
source "$root/deploy/test-billing-r1/run-contracts.sh"
# CPU-intensive race/build suites run after relay/Wallet acceptance; preserve NewAPI overload protection.
phase unified-e-r4-and-producer-contracts
compose up -d mysql-er redis-er > "$state/private/e-services.log" 2>&1
for attempt in {1..90}; do
  if compose exec -T mysql-er mysqladmin ping --silent >/dev/null 2>&1; then break; fi
  sleep 1
done
compose exec -T mysql-er mysql -e 'CREATE DATABASE s1_one_shot'
compose run --rm go-acceptance > "$state/private/go-acceptance.log" 2>&1
python3 - "$state/private/go-acceptance.log" "$state/evidence/go-coverage.json" <<'PY'
import json,pathlib,re,sys
s=pathlib.Path(sys.argv[1]).read_text()
expected=set(re.findall(r'^func (TestCMR4\w+)\(',pathlib.Path('services/business-api/internal/er6/cm_r4_test.go').read_text(encoding='utf-8'),re.M))
passed=set(re.findall(r'^\s*--- PASS: (\S+)',s,re.M))
assert len(expected)==13 and expected <= passed, 'R4 required tests missing or skipped'
initial=set(re.findall(r'^func (TestInitial\w+)\(',pathlib.Path('services/business-api/internal/er6/erinit_test.go').read_text(encoding='utf-8'),re.M))
assert initial and initial <= passed, 'Initial producer tests missing or skipped'
if __import__('os').environ.get('TEST_V5') == 'true':
    required={'TestTaskDIsolated/linux_process_kill_recovery','TestTaskDIsolated/G_H_I_J_payment'}
    assert required <= passed, 'V5 recovery/payment prerequisites missing or skipped'
json.dump({'r4_required':sorted(expected),'r4_passed':True,'initial_passed':sorted(initial),'all_passed':sorted(passed),'skips':re.findall(r'^\s*--- SKIP: (.+)',s,re.M),'not_selected':['TestRC1RealForkJoint: historical pre-R4 freeze bundle; this candidate executes R4 plus actual API Key/fork/Billing contracts separately in the same job']},open(sys.argv[2],'w'),indent=2)
PY
for container in $(compose ps -q); do
  [[ $(docker inspect -f '{{json .HostConfig.PortBindings}}' "$container") =~ ^(null|\{\})$ ]]
done
printf 'Unified runtime contracts completed; frontend job must also succeed before TEST_RC1_CI_PASS. Production and independent release gates remain blocked.\n' > "$state/evidence/rc1-gate.txt"
[[ $fork_failed == 0 ]]
