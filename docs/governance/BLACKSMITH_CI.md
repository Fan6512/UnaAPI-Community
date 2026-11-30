# Blacksmith CI readiness

Status: **blocked by repository ownership model; not enabled** (checked 2026-11-30).

Every job in `.github/workflows/` remains on GitHub-hosted runners. Do not change any `runs-on:` value until Blacksmith confirms the repository is eligible and the GitHub App is installed.

## Eligibility gate

Blacksmith's official [Quickstart](https://docs.blacksmith.sh/introduction/quickstart) states that Blacksmith is limited to GitHub organizations and is not available for personal repositories.

This repository is currently user-owned rather than organization-owned. Therefore:

- Blacksmith cannot currently be installed for this repository under its present ownership.
- If the repository stays under the personal account, keep GitHub-hosted runners.
- To use Blacksmith, the owner must first create or select a GitHub organization and explicitly approve transferring this repository to it. Do not transfer it automatically as part of CI setup.
- After any transfer, verify repository identity, visibility, collaborators, Actions settings, and the exact repository selected in the Blacksmith GitHub App before changing workflows.

Official setup: [Blacksmith Quickstart](https://docs.blacksmith.sh/introduction/quickstart) and [GitHub App administration](https://docs.blacksmith.sh/blacksmith-administration/github-app).

## Why consider Blacksmith

GitHub Actions quota exhaustion has previously blocked jobs before runner allocation. Blacksmith is a possible alternative only after the ownership requirement above is met.

Blacksmith currently documents a free allowance of **3,000 x64 2-vCPU minutes per month per organization**. Higher vCPU sizes consume the allowance proportionally: a 4-vCPU job uses twice the 2-vCPU minutes, and an 8-vCPU job uses four times. Confirm current plan, billing and usage in the Blacksmith dashboard before migration.

Do not assume eligibility for the Blacksmith OSS program: its published criteria include a permissive OSS license. This repository is licensed AGPL-3.0-only, so the OSS program should not be included in budget assumptions unless Blacksmith confirms eligibility in writing.

Sources: [Blacksmith pricing](https://www.blacksmith.sh/pricing), [runner instance types and free-tier accounting](https://docs.blacksmith.sh/blacksmith-runners/overview).

## Runner mapping (proposal only)

Blacksmith currently lists Ubuntu 24.04 and 26.04 runner families. Ubuntu 22.04 is marked deprecated. Start with Ubuntu 24.04 for conservative compatibility with existing Linux CI; consider 26.04 only after compatibility checks.

| Job | Current | Proposed after eligibility and smoke tests |
| --- | --- | --- |
| `public-export-policy` | `ubuntu-latest` | `blacksmith-2vcpu-ubuntu-2404` |
| `changes` | `ubuntu-latest` | `blacksmith-2vcpu-ubuntu-2404` |
| `secret-scan` | `ubuntu-latest` | `blacksmith-4vcpu-ubuntu-2404` |
| `b0a-contract` | `ubuntu-latest` | `blacksmith-2vcpu-ubuntu-2404` |
| `frontend` | `ubuntu-latest` | `blacksmith-4vcpu-ubuntu-2404` |
| `business-api` | `ubuntu-latest` | `blacksmith-4vcpu-ubuntu-2404` |
| `mysql-resource-tests` | `ubuntu-latest` | `blacksmith-4vcpu-ubuntu-2404` |
| `redis-resource-tests` | `ubuntu-latest` | `blacksmith-4vcpu-ubuntu-2404` |
| `observability` | `ubuntu-latest` | `blacksmith-4vcpu-ubuntu-2404` |

The mapping is a starting point, not a performance guarantee. Confirm the exact runner labels in the Blacksmith dashboard before use. The MySQL and Redis jobs use service containers; validate Docker daemon availability and service startup in a dedicated smoke run before migrating those jobs.

Runner reference: [Blacksmith instance types](https://docs.blacksmith.sh/blacksmith-runners/overview).

## Credentials and permissions

- No Blacksmith token, API key, personal access token, SSH key, or deploy key belongs in this repository.
- Install the Blacksmith GitHub App only after the repository is organization-owned; grant it access to this repository only.
- Keep using the automatic `GITHUB_TOKEN` with the existing least-privilege `permissions:` blocks.
- Do not add a `BLACKSMITH_*` secret or a self-hosted runner registration token.
- If another repository is later configured with a `blacksmith-*` runner label, ensure the Blacksmith App also has access to that repository; otherwise jobs may be queued or routed incorrectly.

## Migration steps

1. Decide whether to keep this repository user-owned or transfer it to an organization. This is an owner decision and is not part of routine CI setup.
2. If it remains user-owned, keep `ubuntu-latest`; no Blacksmith workflow changes are possible under the documented eligibility rules.
3. If transferred to an organization, verify the transfer and install the Blacksmith GitHub App with access limited to this repository.
4. Confirm the organization's plan, remaining free minutes, and current runner labels.
5. Change only `public-export-policy` to `blacksmith-2vcpu-ubuntu-2404` for the first smoke test. Keep every step and pinned action SHA unchanged.
6. Verify the job starts, checks out the expected commit, and completes successfully.
7. Migrate the remaining simple jobs one at a time. Test Docker/service containers separately before moving MySQL and Redis jobs.
8. Run one complete `workflow_dispatch` and one pull request through the new runners.
9. Record runner labels, run IDs, usage, and results in the governance ledger.

## Rollback

Change affected `runs-on:` values back to `ubuntu-latest` and rerun the failed jobs. No data migration or credential rotation is required.

If the organization transfer is not approved or Blacksmith eligibility cannot be confirmed, do not change repository ownership or workflow runners; retain GitHub-hosted runners and evaluate GitHub Actions quota/billing or another runner provider separately.
