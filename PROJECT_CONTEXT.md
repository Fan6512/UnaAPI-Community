# UnaAPI public project context

UnaAPI is a unified AI API access platform with an independently maintained user console and administration interface.

## Architecture

- `apps/site`: public website and documentation.
- `apps/console`: user-facing account and API-key console.
- `apps/admin`: administration interface.
- `services/business-api`: Go business API, workers, and database migrations.
- `integrations/new-api`: pinned NewAPI backend integration and corresponding-source materials.
- `deploy`: deployment templates and operational examples.
- `scripts`: development and CI helpers.

The Business API owns application-level identity, wallet, billing, and business records. The integrated backend provides model protocol forwarding and execution capabilities. Browser applications must not receive server-side credentials or call private upstream management interfaces directly.

## Engineering principles

- Keep application identity and branding separate from upstream implementation details.
- Keep secrets in an external secret manager or local ignored environment files.
- Use synthetic data in tests and examples.
- Preserve idempotency, authorization, transaction boundaries, and explicit failure behavior for billing and authentication.
- Treat a successful build as source validation, not as proof of production readiness.
- Preserve third-party notices, licenses, modification records, and corresponding source.

## Repository status

This repository is a public source project. Consult the current GitHub Actions results and published release notes for the exact validation scope of a given revision. Do not infer production deployment, external-provider approval, or operational readiness from the presence of source code.
