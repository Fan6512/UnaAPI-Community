# Blacksmith CI readiness

Status: **not enabled**. Every job in `.github/workflows/` still uses
`ubuntu-latest` (GitHub-hosted runners). This document records the migration
plan so the switch does not require redesigning the workflows or storing new
credentials.

## Why

GitHub Actions quota exhaustion has blocked job startup for this account before
any step ran. Blacksmith provides GitHub Actions-compatible runners and is the
intended CI backend for the public repository. Until the switch is approved and
verified, the GitHub-hosted runners remain the source of truth.

## Runner mapping

Blacksmith installs as a GitHub App on the account or organization and registers
runner labels such as `blacksmith-4vcpu-ubuntu-2204`. Confirm the current labels
in the Blacksmith dashboard before editing workflows.

| Job | Current | Proposed |
| --- | --- | --- |
| `public-export-policy` | `ubuntu-latest` | `blacksmith-2vcpu-ubuntu-2204` |
| `changes` | `ubuntu-latest` | `blacksmith-2vcpu-ubuntu-2204` |
| `secret-scan` | `ubuntu-latest` | `blacksmith-4vcpu-ubuntu-2204` |
| `b0a-contract` | `ubuntu-latest` | `blacksmith-2vcpu-ubuntu-2204` |
| `frontend` | `ubuntu-latest` | `blacksmith-4vcpu-ubuntu-2204` |
| `business-api` | `ubuntu-latest` | `blacksmith-4vcpu-ubuntu-2204` |
| `mysql-resource-tests` | `ubuntu-latest` | `blacksmith-4vcpu-ubuntu-2204` |
| `redis-resource-tests` | `ubuntu-latest` | `blacksmith-4vcpu-ubuntu-2204` |
| `observability` | `ubuntu-latest` | `blacksmith-4vcpu-ubuntu-2204` |

All jobs are Linux. `mysql-resource-tests` and `redis-resource-tests` use service
containers, so the runner image must provide a working Docker daemon. The
workflows do not use macOS or Windows runners.

## Credentials

No Blacksmith token, API key, personal access token, SSH key, or deploy key is
stored in this repository. Blacksmith authentication is a GitHub App installation
owned by the account, not a repository secret. Workflows keep using the automatic
`GITHUB_TOKEN` with the existing least-privilege `permissions:` blocks. The
backup workflow keeps its `contents: read` permission.

Do not add a `BLACKSMITH_*` secret or a self-hosted runner registration token to
this repository.

## Migration steps

1. Install the Blacksmith GitHub App and grant it access to this repository only.
2. Confirm the registered labels in the dashboard.
3. Replace the `runs-on:` value job by job. Keep the pinned action commit SHAs
   and every step unchanged.
4. Run `workflow_dispatch` on `ci` for the `main` branch and confirm all jobs
   start, the service containers initialize, and the artifacts upload.
5. Run one pull request through the new runners before relying on them for
   release gates.
6. Record the runner label, run ID, and result in the governance ledger.

## Rollback

Change `runs-on:` back to `ubuntu-latest` and re-run the failed jobs. No data
migration, credential rotation, or workflow logic change is involved.
