#!/usr/bin/env bash
# Sourced by the RC0 bootstrap; inherits isolated compose and unconditional cleanup.
set -euo pipefail
billing_contract() { compose exec -T runner node /billing-tests/contracts.mjs "$1" >> "$state/private/billing.log" 2>&1; }
phase billing-synthetic-seed
billing_contract seed
billing_contract requests
phase billing-newapi-outage
compose stop newapi > "$state/private/billing-processes.log" 2>&1
compose up -d billing-ingest >> "$state/private/billing-processes.log" 2>&1
outage_observed=false
for attempt in {1..40}; do
  if compose logs --no-color billing-ingest | grep -q 'billing_ingest status=error'; then outage_observed=true; break; fi
  sleep 1
done
[[ $outage_observed == true ]]
compose start newapi >> "$state/private/billing-processes.log" 2>&1
billing_contract ingested
phase billing-partial-completion-and-restart
compose kill -s SIGKILL billing-ingest >> "$state/private/billing-processes.log" 2>&1
compose up -d billing-ingest >> "$state/private/billing-processes.log" 2>&1
billing_contract partial-arm
compose up -d billing-settlement >> "$state/private/billing-processes.log" 2>&1
billing_contract partial-observed
compose kill -s SIGKILL billing-settlement >> "$state/private/billing-processes.log" 2>&1
billing_contract partial-release
compose up -d billing-settlement >> "$state/private/billing-processes.log" 2>&1
billing_contract settled
compose restart billing-ingest billing-settlement >> "$state/private/billing-processes.log" 2>&1
billing_contract replay
phase billing-holds-and-recovery
compose stop billing-settlement >> "$state/private/billing-processes.log" 2>&1
billing_contract anomaly-holds
compose start billing-settlement >> "$state/private/billing-processes.log" 2>&1
billing_contract anomaly-recovered
phase billing-insufficient-and-recovery
compose stop billing-settlement >> "$state/private/billing-processes.log" 2>&1
billing_contract anomaly-insufficient
insufficient_since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
compose start billing-settlement >> "$state/private/billing-processes.log" 2>&1
billing_contract anomaly-insufficient-check
insufficient_observed=false
for attempt in {1..40}; do
  if compose logs --no-color --since "$insufficient_since" billing-settlement | grep -Eq 'skipped_insufficient=[1-9][0-9]*'; then insufficient_observed=true; break; fi
  sleep 1
done
[[ $insufficient_observed == true ]]
billing_contract anomaly-fund
billing_contract anomaly-recovered
phase billing-reconciliation-injected-inconsistency
compose stop billing-ingest billing-settlement >> "$state/private/billing-processes.log" 2>&1
billing_contract anomaly-inconsistent
compose up -d billing-reconcile >> "$state/private/billing-processes.log" 2>&1
billing_contract anomaly-reconciled
billing_contract final
compose ps --format json > "$state/evidence/billing-processes.json"
printf 'BLOCKED: TEST-RC1 awaits E fixed Channel Mirror SHA and a single integrated rerun. Original RC0 channel duplicate contract retained unchanged.\n' > "$state/evidence/rc1-gate.txt"
