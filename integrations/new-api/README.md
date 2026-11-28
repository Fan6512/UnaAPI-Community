# NewAPI backend integration

UnaAPI integrates the NewAPI backend for model protocol forwarding. The pinned upstream identity, corresponding Fork commit/tree, and source-bundle checksum are recorded in [manifest.json](manifest.json).

## Materialize the pinned source

Requirements: Git and PowerShell. Choose a destination directory that does not already exist.

```powershell
pwsh -NoProfile -File integrations/new-api/scripts/materialize.ps1 -Destination ./new-api-source
```

The materializer verifies the source bundle, checks that the pinned upstream commit is available, fetches the fixed Fork commit, checks ancestry, and verifies the resulting commit and tree. Existing destination directories are rejected.

## Source and license obligations

The repository retains the upstream `LICENSE`, `NOTICE`, and `THIRD-PARTY-LICENSES.md` materials and records the Una modification inventory. Do not remove or replace upstream copyright notices. The UnaAPI license does not supersede licenses that apply to integrated third-party components.

When distributing binaries or providing a network service, review the applicable license terms and provide corresponding source and notices as required. The fixed bundle is an input to reproduce the reviewed Fork source; it is not by itself a release artifact or production deployment.

## Change control

- Update the manifest only after independently verifying the upstream commit, Fork commit, result tree, and artifact checksum.
- Keep the corresponding-source bundle and license inventory synchronized with the manifest.
- Use synthetic fixtures for tests; never include supplier credentials, private runner instructions, production logs, or internal environment details in public documentation.
- Build and deployment decisions require separate review.
