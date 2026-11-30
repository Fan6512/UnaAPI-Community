# Blacksmith CI readiness

Status: **not enabled; optional future optimization** (checked 2026-11-30).

Every job in `.github/workflows/` remains on GitHub-hosted runners. The preferred initial CI path for this project is to retain those runners when the repository becomes public; Blacksmith is not required merely to avoid private-repository Actions quotas.

## Recommended default: GitHub-hosted runners after publication

GitHub documents standard GitHub-hosted runner usage as **free and unlimited for public repositories**. Therefore, after the owner approves making this repository public, first retry the existing `ubuntu-latest` workflows without changing runner configuration.

- If the workflows start and pass, keep GitHub-hosted runners. This avoids an organization transfer, another CI vendor, and additional setup.
- If they remain blocked, inspect the exact GitHub billing/Actions restriction before choosing an alternative. Public standard-runner use is documented as free; do not assume an old private-repository quota failure will necessarily persist.
- This statement applies to standard GitHub-hosted runners. Larger runners and artifact/cache storage have separate billing rules.

Source: [GitHub Actions billing and usage](https://docs.github.com/en/actions/concepts/billing-and-usage).

## Blacksmith eligibility gate

Blacksmith's official [Quickstart](https://docs.blacksmith.sh/introduction/quickstart) states that Blacksmith is limited to GitHub organizations and is not available for personal repositories.

This repository is currently user-owned rather than organization-owned. Therefore:

- Blacksmith cannot currently be installed for this repository under its present ownership.
- If the repository stays under the personal account, keep GitHub-hosted runners.
- To use Blacksmith, the owner must first create or select a GitHub organization and explicitly approve transferring this repository to it. Do not transfer it automatically as part of CI setup.
- After any transfer, verify repository identity, visibility, collaborators, Actions settings, and the exact repository selected in the Blacksmith GitHub App before changing workflows.

Official setup: [Blacksmith Quickstart](https://docs.blacksmith.sh/introduction/quickstart) and [GitHub App administration](https://docs.blacksmith.sh/blacksmith-administration/github-app).

## Blacksmith pricing and OSS eligibility

Blacksmith currently documents a free allowance of **3,000 x64 2-vCPU minutes per month per organization**. Higher vCPU sizes consume the allowance proportionally: a 4-vCPU job uses twice the 2-vCPU minutes, and an 8-vCPU job uses four times. Confirm current plan, billing and usage in the Blacksmith dashboard before migration.

Do not assume eligibility for the Blacksmith OSS program: its published criteria include a permissive OSS license. This repository is licensed AGPL-3.0-only, so the OSS program should not be included in budget assumptions unless Blacksmith confirms eligibility in writing.

Sources: [Blacksmith pricing](https://www.blacksmith.sh/pricing), [runner instance types and free-tier accounting](https://docs.blacksmith.sh/blacksmith-runners/overview).

## Runner mapping (proposal only)

Blacksmith currently lists Ubuntu 24.04 and 26.04 runner families. Ubuntu 22.04 is marked deprecated. If Blacksmith becomes eligible and is selected, start with Ubuntu 24.04 for conservative compatibility with existing Linux CI; consider 26.04 only after compatibility checks.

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

1. After public release, run the existing `workflow_dispatch` and one PR using the unchanged `ubuntu-latest` runners.
2. If all jobs start and pass, retain GitHub-hosted runners and close the Blacksmith migration item.
3. If the owner wants Blacksmith for performance or observability, decide whether to keep the personal repository or explicitly transfer it to an organization. Transfer is an owner decision, not routine CI setup.
4. If transferred, verify the transfer and install the Blacksmith GitHub App with access limited to this repository.
5. Confirm the organization's plan, remaining free minutes, and current runner labels.
6. Change only `public-export-policy` to `blacksmith-2vcpu-ubuntu-2404` for the first smoke test. Keep every step and pinned action SHA unchanged.
7. Verify the job starts, checks out the expected commit, and completes successfully.
8. Migrate remaining jobs one at a time. Test Docker/service containers separately before moving MySQL and Redis jobs.
9. Run one complete `workflow_dispatch` and one pull request through the new runners; record runner labels, run IDs, usage, and results in the governance ledger.

## Rollback

Change affected `runs-on:` values back to `ubuntu-latest` and rerun the failed jobs. No data migration or credential rotation is required.

If the organization transfer is not approved or Blacksmith eligibility cannot be confirmed, do not change repository ownership or workflow runners. Keep GitHub-hosted runners and investigate any remaining GitHub billing or Actions restriction directly.
