# TEST-BILLING-R1 / TEST-RC1 preparation

Run `.github/workflows/test-billing-r1.yml` on the dedicated test branch with GitHub-hosted Ubuntu 24.04. It sets `TEST_BILLING_R1=true` and invokes the existing RC0 bootstrap, adding three real Billing processes from the same fixed Business image. It does not run historical deployment scripts.

Only test materials may differ from source baseline `c0608bf70df86188e98fa2fc51ec2c89b929ccf8`. The seven-patch manifest, hashes and resulting NewAPI tree remain verified by RC0 preparation. All data, keys and initial wallet adjustments are synthetic. Services have no host port bindings and use an internal project network. Billing credentials are temporary and have no production permissions.

`billing-results.json` contains per-layer assertions and independent arithmetic. `billing-workers.sha256`, `source.json`, `image-identities.txt`, `billing-processes.json` and sanitized runtime logs identify actual executables and execution. A worker printing `status=ok` alone does not pass a contract.

The shared EXIT trap sanitizes generated credentials/raw API keys, performs project-scoped `down --volumes --remove-orphans`, and checks containers and volumes are absent. Each Actions run creates a new isolated project. No ledger/history is deleted to make a retry pass.

## Unified RC1 gate (pending E delivery)

Billing R1 was explicitly accepted and closed by the user on 2026-10-15: tested SHA `f3c360b93b5e3242400df9c57b4d60421f20b092`, successful run `38696792339`, evidence commit `6fef14e4118844ec64ddeaa34116f605318a295d`. Retain the three-layer contracts, independent Oracle, SIGKILL recovery and reconciliation fault injection. Do not rebuild that accepted environment or open broad Billing development solely to prepare RC1.

The initial-producer fix `47123a9e2f95f633464070288de965bafd83c9c2` is user-reported, not yet integrated into this candidate. After E supplies its immutable Channel Mirror fix SHA, verify ancestry or exact changes for all three producers before selecting a new Business source baseline. Record ordinary Worker, manifest/fork tree, test SHA and image/binary identities together; rebuild and rerun on that same combination.

E's delivery must include actual real-fork targeted regression evidence. Lock migration identities as well as component and script identities. The current CI source-freeze guard remains tied to E-R8: when the authorized E changes are integrated, replace it with a reviewed immutable candidate source guard; do not remove source-freeze verification. Publish `TEST_RC1_CI_PASS` only after the entire selected combination passes in the same Ubuntu joint run.

Before adding a valid-but-wrong-user attribution negative case, establish the authoritative ownership contract and its supported observable facts. Do not infer ownership equality from NewAPI owner user ID or invent a new funds rule. Broader price combinations and exact Ingest mid-page crash remain UNVERIFIED until directly exercised.

Required Channel Mirror extensions, currently UNVERIFIED: A confirmed/B unconfirmed mappings on one channel; ID resolved from another mapping; remote success before local confirmation with lost response; SIGKILL after Business confirmation before Outbox completion; credential/version changes; concurrent mutation; wrong remote ID. Preserve `deploy/test-rc0/channel-outbox.mjs` and original run 38689268439 evidence. Never weaken its duplicate replay assertion.

Unified RC1 also requires API Key lifecycle/recovery, three initial producers, Billing three layers, E5/E7/E8/S1 necessary regressions, Console/Admin existing tests and builds. Separate branch successes cannot satisfy this gate. Gateway/Playground and production release gates remain separate.

Billing may report `TEST_BILLING_R1_PASS` independently. This candidate cannot report `TEST_RC1_PASS`; overall `UNAAPI_E_INTEGRATION_BLOCKED` remains.
