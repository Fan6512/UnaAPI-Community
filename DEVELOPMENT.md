# Public development guide

This guide covers local development of the public UnaAPI source tree. It is not a production deployment runbook and does not contain private infrastructure, credentials, or release authorization.

## Requirements

- Node.js 24 and the pnpm version declared by the root `package.json`
- Go version declared by `services/business-api/go.mod`
- Docker Compose for MySQL/Redis resource tests

## Install

```bash
corepack enable
pnpm install --frozen-lockfile
```

## Frontend

```bash
pnpm run dev:site
pnpm run dev:console
pnpm run dev:admin
```

Use the matching `.env.example` as a template. Put local values in ignored environment files and never commit real credentials or production configuration.

## Business API

```bash
cd services/business-api
go test ./... -count=1
go vet ./...
```

Run the server only against a disposable local environment with locally supplied configuration. Do not point tests or migrations at production services.

## Resource tests

The repository provides dedicated CI scripts for real MySQL and Redis resource tests:

```bash
bash scripts/ci/run-mysql-resource-tests.sh
bash scripts/ci/run-redis-resource-tests.sh
```

Use disposable local containers and synthetic test data. A unit-test pass does not replace resource, integration, or release validation.

## Pull requests

- Keep changes focused and document the tests that were actually run.
- Update `policies/public-export/allowlist.txt` for every new, renamed, or removed tracked path.
- Follow [Public Export and Privacy Governance](docs/governance/PUBLIC_EXPORT_POLICY.md).
- Do not include internal runbooks, private operational evidence, personal data, customer records, credentials, or production logs.
- Keep deployment and production release decisions separate from source-code changes.
