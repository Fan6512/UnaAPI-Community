# NewAPI backend integration

UnaAPI uses the NewAPI backend for model inference. The integration supports reservation-bound OpenAI Images, OpenAI Chat Images, Ark and SiliconFlow adapters.

[manifest.json](manifest.json) records the pinned upstream commit, Fork commit and tree, and source bundle checksum. The bundle requires the pinned upstream Git object.

## Materialize

Git and PowerShell required. Use a destination that does not exist:

```powershell
pwsh -NoProfile -File integrations/new-api/scripts/materialize.ps1 -Destination C:\tmp\una-new-api-rc46
```

`-Source` accepts a trusted local Git clone containing the fixed upstream object when network access is unavailable. Local-source verification does not verify default network clone path. The script checks artifact names/hashes before cloning, verifies bundle prerequisites, checks out exact Fork commit and verifies upstream ancestry plus result tree. Existing destinations are rejected and never overwritten. Failed clones may leave a partial destination for inspection.

Regenerate artifact from an independently verified Fork clone, preserving fixed commits:

```powershell
git -C <fork-clone> bundle create <output>/fork-candidate.bundle 7d8b91268dab69d7150f345c448b5e250163146a..refs/heads/codex/una-img002-prd
```

Update tracked SHA-256 only after separately verifying commit/tree and candidate evidence. Bundle bytes may differ across Git versions; recorded hash identifies reviewed bytes.

## Reproduce the PR-D Chat isolation test

This is a **synthetic test only**, not an adapter release receipt or a real supplier test. Keep the tracked `imageAdapterReceipts` registry empty. The test accepts one valid Base64 image (bare data URI or Markdown image), not a Chat URL response; unsupported or ambiguous results remain HOLD.

1. On a build workstation with Go 1.25.1, Python 3, Git and the dependencies available, check out the reviewed UnaAPI revision. Create an empty scratch directory outside the checkout. Run from the repository root:

   ```sh
   python3 scripts/img74-build-chat-test.py /path/to/existing-scratch-dir
   ```

   The helper computes a SHA-256 index of the checked-out Chat and FINAL large-image fixtures and their pricing fixture, creates an ephemeral Go overlay inserting only the synthetic Chat receipt, and invokes `go test -c -mod=readonly -trimpath -overlay ... ./internal/isolation` for Linux amd64 with CGO disabled. It never edits tracked source or builds a Business service. Keep its JSON stdout as the new build receipt. Never deploy or distribute this test binary. The generated overlay path/hash and binary hash can differ from the historical run; use the new receipt, not the old hashes, for a new run.

2. Materialize the exact Fork commit/tree using the instructions above and verify the manifest, upstream ancestry and bundle SHA-256. Build the Linux amd64 backend with Go 1.26.10, CGO disabled, using the backend-only `web/dist/index.html` embed placeholder (see `release/Dockerfile.backend`). Record `go version -m` and SHA-256; the binary must identify the pinned Fork revision, not a previous fork46 build. The historical runner filename `fork46` is not a version assertion.

3. Only on the verified task-owned isolated Linux host named by `EXPECTED_TEST_HOST` in `<internal-test-runner>`, prepare the exact allowlisted Chat directory `<isolated-work-dir>/img74-chat` (do not overwrite prior evidence or reuse unrelated files). The directory needs the new test executable named `business-isolation.test`, verified Fork executable named `fork46`, and a clean `repo/` source export of the same reviewed revision containing `services/business-api`, `deploy/openresty` and the runner. The pinned MySQL, Redis and Gateway images in the runner must already be present. In that task directory, create manifests over the actual inputs:

   ```sh
   sha256sum fork46 business-isolation.test > joint-binary.sha256
   find repo -type f -print0 | LC_ALL=C sort -z | xargs -0 sha256sum > source.sha256
   EXPECTED_TEST_HOST=<isolated-test-host> bash repo/<internal-test-runner> <isolated-work-dir>/img74-chat chat
   ```

   The host, path, local Docker context, no-network, no-bind and ownership checks are intentional. The Chat fixture creates the mock HTTPS CA file in the shared disposable container before calling the Fork; `SSL_CERT_FILE` points to it. The runner maps `newapi` to loopback inside that container because `NewCommercialHandler` uses the fixed internal hostname. No production services, credentials or paid calls are needed.

4. Preserve the actual `evidence/<run>/test.log`, `result.txt`, input manifests and build receipt in the task-owned evidence directory. Verify the original run log against `chat_e2e.raw_test_log_sha256` in the historical receipt if the original file is still available. Review for secrets before sharing a small sanitized log or excerpt and record its own hash if redacted; never reconstruct an original log from a summary. The historical raw log has not been retrieved in this follow-up. The original 10.06s PASS remains executor-reported, not a new independent E2E result.

### FINAL large Chat case (candidate, not yet executed on the joint stack)

The separate test `TestIMG002FinalChatLargeImageE2E` uses a deterministic synthetic 1152×1152 PNG of approximately 4 MB, rather than storing a binary fixture. It asserts the initial response, persisted HOLD result, charged result and replay contain the same bytes; the client read limit is 16 MiB and the MySQL packet limit is checked. It also retains the small Chat test's malformed response and one-debit assertions.

Use the same isolated build helper, pinned Fork, checksums and container safety requirements above. Prepare a **new** task-owned directory `<isolated-work-dir>/img002-final` on the verified test host, then invoke:

```sh
EXPECTED_TEST_HOST=<isolated-test-host> bash repo/<internal-test-runner> <isolated-work-dir>/img002-final chat-large
```

Do not reuse the historical task directory or copy a test binary built from older sources. The standalone fixture test can be run with `go test ./internal/isolation -run '^TestIMG002FinalLargePNGFixture$' -count=1 -v` from `services/business-api`. A standalone fixture PASS is not a joint E2E or publication receipt.

## Contracts and ownership

Backend-only fork retains `una-token-provision.v1`, `una-channel-mirror.v2` and exports `una-billing-logs.v2`. Business retains legacy log-reader compatibility; new identity-required facts must not be consumed by a legacy v1 consumer. Public NewAPI frontend and management endpoints must not be exposed. Raw-key delivery remains `sk-una-*`; native storage remains `una-*`. Machine calls use existing private credential boundary; never commit credentials.

Business owns historical sales revisions, accepted-time policy selection, RMB calculations, wallet deductions and immutable pending operations. Text/per_token and Image/per_image share a sales policy and request price identity; procurement cost remains independent of sales discounts. Fork fixes server request ID, accepted UTC, public model and immutable acceptance identity once across retries; successful execution Mapping identity is recorded separately. It does not select RMB tiers or calculate wallet charges.

Manual sales changes reuse persistent operations: close the affected model, confirm exact necessary Mapping receipts, save one revision, synchronize and resume. Daily policy boundaries do not trigger Mirror changes. Fork uses the existing database Options row as a cross-process submission barrier and holds its shared permit through upstream response headers, releasing before stream-body consumption. Common gate generation and per-Mapping execution operation remain distinct; partial synchronization stays closed until exact required versions exist. Every selected submission Mapping must itself match a current required ID/version tuple; a request accepted under an older sales revision may retry through a current valid Mapping while retaining its original acceptance identity. Native USD expressions do not become RMB wallet authority. Concurrent native-admin pricing edits remain outside the verified contract.

Billing exports only redacted factual usage, stable SQL cursors and source-history boundaries. Estimated/ambiguous usage stays unknown; historical snapshots are retained, and missing or unverifiable new request identities stay on Hold. Stored V2 image snapshots retain their original amounts; new V3 facts use historical identity and verified actual image quantity. ClickHouse remains fail closed. Native channel failure isolation survives ordinary Business mirror updates. Protected legacy mappings must not be synchronized merely because this artifact exists.

## Distribution gate

`release/release.py verify` checks exact Fork commit/tree, upstream ancestry, artifact inventory/hash, retained licenses, modification inventory and supplied CycloneDX SBOM. The source SBOM lists the Go modules used by the Linux amd64 backend with CGO disabled. Build and verify the image-specific SBOM when generating an authorized release. `package` retains licenses, modifications, SBOM and deterministic corresponding source.

`release/Dockerfile.backend` uses rc46 `web/dist` backend placeholder; no NewAPI frontend build. Preserve upstream LICENSE/NOTICE/third-party notices and publish corresponding source as required by AGPL.
