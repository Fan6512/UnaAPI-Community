# Billing log ingestion proof of concept

A self-contained test harness for evaluating log ingestion properties against a compatible API implementation.

## What it checks

- Stable unique identifiers across repeated snapshots
- Deterministic cursor ordering
- Idempotent billing-field snapshots
- Observation latency and overlap-window estimates
- Stable attribution to a synthetic token identifier

The harness is intended for disposable test environments with synthetic data. It is not a production billing service, a deployment runbook, or evidence that any particular live system has passed acceptance.

## Components

- `analyze.py`: evaluates captured snapshots and reports gate results
- `run-poc.sh`: starts the local test stack, creates synthetic traffic, captures snapshots, and invokes the analyzer
- `docker-compose.yml`: local test dependencies
- `fake-upstream*.conf`: fake upstream configurations
- `cursor-design.md`: describes the cursor and overlap approach

## Run

```bash
NEWAPI_IMAGE=<compatible-image-tag> ./run-poc.sh
```

Use only disposable local resources and synthetic accounts. Review the Compose file before execution. The script may create and remove local containers and volumes; do not point it at production services or data.
