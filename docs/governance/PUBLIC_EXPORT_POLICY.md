# Public Export and Privacy Governance

## Purpose and current baseline

This policy governs files admitted to the public repository and every future export from the private UnaAPI repository.

The public repository has an independent, sanitized Git history. The admitted inventory is exactly the path list in [allowlist.txt](../../policies/public-export/allowlist.txt); its size and contents change only through reviewed pull requests. Do not import the private repository's `.git` directory, branches, tags, reflogs, or commit history, and do not treat any earlier public export as a baseline to restore.

The inventory is an exact, repository-relative file list: no glob, directory prefix, or implicit inheritance is accepted. Any newly tracked or renamed file requires an explicit allowlist update in the same reviewed change. Deleted paths must be removed.

## Non-negotiable rules

1. Public export is an allowlist operation, not a copy-all operation. Start from a clean export workspace and copy only reviewed paths.
2. Never use `git push --mirror`, copy the private `.git` directory, or publish private branches, tags, reflogs, bundles, worktrees, or local agent state.
3. Never export real credentials, API keys, access tokens, passwords, private keys, certificates, session cookies, production environment files, database dumps, backups, logs, customer records, payment records, personal identity data, or screenshots containing private information.
4. Do not publish private hostnames, server addresses, absolute workstation paths, internal service URLs, account identifiers, private repository links, internal issue/PR references, unpublished product plans, or private operational procedures unless the owner has explicitly approved a sanitized public version.
5. Keep public examples synthetic. Use reserved example domains and documentation-only addresses; do not copy values from production systems.
6. Keep third-party license notices, source correspondence, modification notices, and required corresponding source intact. Do not treat this project's AGPL license as replacing third-party licenses.
7. The public `.gitignore` excludes common machine-local files only. Exact exclusions for a private workspace belong in that workspace’s local `.git/info/exclude` and must not be copied into public source. The exact allowlist is the public admission control. A `.gitignore` rule is only a local convenience. It does not remove a tracked file, protect a file already committed, or sanitize Git history.

## Exact allowlist and automated gate

- `policies/public-export/allowlist.txt` lists every tracked file admitted to this public repository, one exact path per line.
- Comments begin with `#`; blank lines are ignored. Paths must use forward slashes and be repository-relative.
- `scripts/ci/check-public-export.py` compares the allowlist with `git ls-files`, rejects unlisted or stale entries, rejects unsafe path forms and common secret-bearing file types, and rejects symlinks, submodules and unresolved index entries.
- The checker additionally rejects generic local/private-data path components, unsafe file types, and non-regular index entries. It does not embed the names of private workspaces or internal operational files. The checker is intentionally conservative. A passing path check means only that the path is on the approved inventory; it does not certify the contents as non-sensitive.
- A path addition, rename, or removal must update the inventory and explain why the file belongs in the public product. The reviewer must inspect the complete file, not just its filename or diff summary.

## Required review before every export or public PR

### 1. Scope and provenance
- Keep the exact private source SHA and public candidate mapping in a private audit record. Public PRs may refer only to public commit identities and a sanitized change summary.
- Confirm the export is based on the intended source commit and a clean, isolated workspace.
- Confirm only approved files are present; do not copy private Git history.
- Review every added, renamed, copied, generated, and binary file.

### 2. Content privacy
Inspect source, comments, documentation, examples, tests, fixtures, screenshots, metadata, and build files for:
- credentials, tokens, passwords, keys, certificates, cookies, signed URLs, and private environment values;
- real IP addresses, hostnames, ports, domains, absolute paths, usernames, email addresses, phone numbers, account or customer identifiers;
- internal repository names, private branch names, private PR/issue links, internal project codenames, operational runbooks, and unpublished plans;
- production logs, database exports, billing/order/payment data, support records, and personal information;
- embedded metadata in images, PDFs, office files, archives, and other binary assets.

Do not paste a suspected secret or personal record into a PR comment, issue, CI log, or chat. Report only the path and a redacted description.

### 3. Automated scans
- Perform the full review and scans in a clean, non-public workspace **before any push**, including a temporary public branch or draft PR. CI is a second check, not a pre-publication confidentiality boundary.
- Do not give public workflows private-repository credentials or production access. Private consumers pull and verify public artifacts; do not push private materials from a public job.
- Run the public-export path checker.
- Run Gitleaks against the checked-out source tree.
- Run Gitleaks against all refs in the isolated candidate history; CI uses a full-history checkout and scans all locally fetched refs. This is not a scan of every remote or cached object.
- Review every scanner finding. An exception must be exact, narrow, path-scoped, value-scoped, documented, and owner-approved. Never add broad rule or path suppressions to make a scan green.
- A clean secret scan is not a complete personal-data or business-confidentiality review. Inspect nested Git bundles separately, including their refs, commit metadata, introduced objects and source trees.

### 4. Licensing and release readiness
- Verify the applicable AGPL-3.0-only notices and all third-party license obligations.
- Verify the NewAPI upstream/Fork manifest, source bundle, notices, and modification records remain consistent.
- Keep source-preview status distinct from a complete build, integration, or production-release claim.
- Do not publish binaries or production deployments as part of a source-export PR unless separately authorized.

## Pull request requirements

Every public-export PR must state:
- public candidate SHA and whether the change is community-native or a reviewed export; do not disclose private commit IDs, refs, or evidence links;
- files added, removed, renamed, or materially changed;
- why each new path is public and its allowlist change;
- source-tree and full-history secret scan results;
- content/privacy review result, including binary metadata review when applicable;
- license and third-party notice review;
- tests run and any explicitly unrun checks.

Changes to this policy, allowlist, checker, CODEOWNERS, `.gitignore`, or CI security workflow require owner review. Configure the default branch to require the public-export policy and secret-scan checks, restrict direct pushes, and require independent review where a separate eligible reviewer exists; the CODEOWNERS file alone does not enforce branch protection.

## Incident response

If sensitive information is found after publication:
1. Revoke or rotate affected credentials immediately.
2. Stop further exports and identify all affected commits, releases, artifacts, caches, and mirrors.
3. Remove the material from the current tree and, where necessary, coordinate a history rewrite; deleting a file in a later commit does not erase public history.
4. Treat previously public information as potentially copied or cached. Do not assume history rewriting makes a credential safe.
5. Record a redacted incident note without reproducing the sensitive value.

## Limitations

No path allowlist, ignore file, or automated scanner can prove that a repository contains no private information. Public release requires both automated checks and a human content review. When ownership or sensitivity is unclear, keep the file private until the owner explicitly approves a sanitized public version.
