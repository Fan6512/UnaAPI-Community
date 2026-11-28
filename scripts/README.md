# Public development and CI scripts

This directory contains scripts that support the public source tree.

- `scripts/ci/`: CI selectors, resource-test runners, source checks, and public-export policy checks.
- `scripts/`: focused build, validation, and development helpers used by the repository.

Run scripts from a clean checkout and inspect their arguments before use. CI and local development scripts must use synthetic data and disposable resources. Scripts that mutate production systems, access private infrastructure, or require private credentials do not belong in this public repository.

For file additions and changes, follow [Public Export and Privacy Governance](../docs/governance/PUBLIC_EXPORT_POLICY.md).
