# Blacksmith CI readiness

Status: **organization connected; repository transfer and runner migration pending** (checked 2026-11-30).

## Current verified state

- GitHub Organization: `Una-CN` exists. The organization page currently shows one member (`Fan6512`) and one existing private repository (`CI-Test`).
- Blacksmith dashboard: `Una-CN` is visible and the dashboard offers **Migrate to Blacksmith**. This confirms the organization is available in Blacksmith; it does not mean either project repository has been migrated.
- Project repositories are still owned by the personal account:
  - `Fan6512/UnaAPI-Community` — public.
  - `Fan6512/una-seller` — private.
- Neither target name is present in the currently visible organization repository list.
- No workflow `runs-on:` value has been changed yet.

Blacksmith is organization-only; personal repositories cannot use Blacksmith runners. See the [official Quickstart](https://docs.blacksmith.sh/introduction/quickstart).

## Important GitHub Free organization limitation

The selected organization plan is GitHub Free.

GitHub Free for organizations supports protected branches and repository rulesets on **public** repositories, but not on **private** repositories. Private repositories need GitHub Team or GitHub Enterprise Cloud for those protections. See [protected branches](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-protected-branches/about-protected-branches) and [ruleset availability](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/available-rules-for-rulesets).

This affects `una-seller`: transferring it as a private repository into `Una-CN` on GitHub Free removes the ability to enforce protected-branch / required-status-check rules there. PRs and CI can still run, but GitHub will not enforce those private-repository merge gates.

Decision required before transferring `una-seller`:
1. Upgrade `Una-CN` to GitHub Team before transfer (recommended if required CI checks and main-branch protection must remain enforceable); or
2. Keep `una-seller` private under the personal account and defer Blacksmith for that repo; or
3. Transfer it to the Free organization and explicitly accept the loss of private-repository branch protections.

Do not transfer the private repository until this trade-off is accepted.

## Repository transfer sequence

1. Transfer public `UnaAPI-Community` from `Fan6512` to `Una-CN`, preserving its public visibility and repository name.
2. Transfer private `una-seller` only after the GitHub Free vs Team decision above.
3. Verify the canonical URLs, visibility, default branch, branches/tags, open PRs/issues, releases, Actions settings, secrets/environments, and collaborator access.
4. Update local clones to the canonical `Una-CN` remotes. GitHub redirects old repository URLs, but canonical remotes avoid relying on redirects.
5. Review the Blacksmith GitHub App installation's repository access. Grant it access to each repository that will use a `blacksmith-*` runner label; selected-repository access is preferred over all-repository access.

GitHub transfer prerequisites and retained data are documented in [Transferring a repository](https://docs.github.com/en/repositories/creating-and-managing-repositories/transferring-a-repository).

## Blacksmith pricing and runner budget

Blacksmith currently includes **3,000 x64 2-vCPU minutes per month per organization**. All repositories under `Una-CN` share this allowance. Higher vCPU counts consume proportionally more allowance; Windows 2-vCPU minutes consume 2x, and macOS 6-vCPU minutes consume 20x x64 2-vCPU minutes. Usage beyond the free allowance is billed under Blacksmith's pricing.

Sources: [Blacksmith pricing](https://www.blacksmith.sh/pricing) and [runner instance types / free-tier accounting](https://docs.blacksmith.sh/blacksmith-runners/overview).

## Current workflow inventory

### UnaAPI-Community

- `.github/workflows/ci.yml`: 9 Ubuntu jobs.
- `.github/workflows/codeql.yml`: 1 Ubuntu job.
- `.github/workflows/encrypted-history-backup.yml`: 1 Ubuntu job.
- CI includes MySQL 8.4 and Redis 7 service-container jobs. These must receive a dedicated smoke run before their runner is switched.

### una-seller

- `.github/workflows/ci.yml`: 4 Ubuntu jobs; the Go backend job uses PostgreSQL 17 as a service container.
- `.github/workflows/windows-desktop.yml`: 2 Ubuntu jobs and 1 Windows job.
- The Windows job builds/packages the desktop app. Blacksmith Windows runners are currently Public Beta, so keep this job on `windows-latest` until a separate manual smoke run proves compatibility.

## Runner mapping and staged migration

Use the stable Ubuntu 24.04 image initially to minimize OS changes from the current workflows:

| Current runner | Initial Blacksmith runner | Notes |
| --- | --- | --- |
| `ubuntu-latest` | `blacksmith-2vcpu-ubuntu-2404` | Start with one low-risk job; migrate others after verification |
| `ubuntu-latest` (resource-heavy) | `blacksmith-4vcpu-ubuntu-2404` | Use only where the 2-vCPU runner is insufficient |
| `windows-latest` | `blacksmith-2vcpu-windows-2025` | Public Beta; separate smoke test first |

Blacksmith Quickstart currently shows `blacksmith-2vcpu-ubuntu-2604` as its default Ubuntu mapping; the runner catalog also lists Ubuntu 24.04 and 26.04. Use 24.04 for the first migration to avoid silently changing the OS baseline, and confirm the exact labels in the dashboard before editing workflows.

Suggested order:
1. After transfer, verify Blacksmith app access to the target repository.
2. For each repo, migrate only one low-risk Ubuntu job first (for example, `Changed Files` in una-seller or `public-export-policy` in UnaAPI-Community).
3. Verify checkout, expected commit SHA, logs, artifacts, and workflow result.
4. Migrate remaining simple Ubuntu jobs.
5. Test PostgreSQL 17, MySQL 8.4, and Redis 7 service-container jobs separately.
6. Keep the Windows desktop packaging job on GitHub-hosted `windows-latest` until the Blacksmith Windows Public Beta smoke test passes.
7. Run one complete CI workflow and one PR on each repository; record runner labels, run IDs, duration, and Blacksmith usage.

Blacksmith's GitHub App has permissions for Actions, code, pull requests, workflows, and organization self-hosted runners so its migration wizard can create workflow PRs. It does not directly access organization or repository secrets. See [Blacksmith security](https://www.blacksmith.sh/security).

## Rollback

For any migrated job, change its `runs-on:` value back to `ubuntu-latest` (or `windows-latest`) and rerun the failed job. No data migration or credential rotation is required.
