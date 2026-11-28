# Community deployment assets

This directory contains example container definitions and release tooling for operators who choose to self-host UnaAPI Community. It is not a production deployment approval, a managed hosting service, or a runbook for any particular operator.

## Before deployment

1. Review the Dockerfiles, Compose configuration, release scripts, and every environment variable for the exact version you intend to run.
2. Create your own environment files from the adjacent `.env.example` templates. Supply unique secrets through a secret manager or protected local files; never commit real values.
3. Configure your own public hostname, TLS termination, trusted proxy settings, allowed upstream hosts, mail provider, and storage locations.
4. Keep MySQL, Redis, internal APIs, and administrative services on private networks. Expose only the intended public entry points.
5. Configure administrator MFA, rate limits, backups, monitoring, and a tested restore procedure before accepting real users or payments.
6. Test upgrades and rollback in a disposable environment before changing a live deployment.

## Release tooling

The release installer accepts an immutable release identifier, a source archive, the exact source commit, and the pinned upstream bundle. Consult the script's argument validation and the matching source manifest before use. Do not substitute moving branch names for immutable release identities.

Example shape only (replace every placeholder with values from your own approved build):

```bash
bash install-release.sh <release-id> <source-archive> <40-character-commit> <upstream-git-bundle>
```

This example is not a complete production procedure. Validate the release artifact, environment, database migration, health checks, and rollback path independently.

## Security notes

- Never put credentials, private keys, customer data, database dumps, or production logs in Git.
- Do not reuse development or test credentials in production.
- Do not run migration or recovery scripts against a live environment without a separate change approval and verified backup.
- Treat all examples as templates; operators are responsible for adapting and securing their own infrastructure.
