# S4 measured migrator package

This interface separates the measured migrator from the application image and
its embedded migrations. It does not authorize a migration or production release.
Do not use `deploy/business-initial/install-release.sh` for 0035: its legacy
Compose service still uses the application image's embedded migrator. Once
migration invocation is attempted, the installer's failure guard exits with
`SCHEMA_STATE_UNKNOWN` and prevents automatic rollback to old services; before
that attempt, the existing service rollback remains. This guard neither stops
running writers nor restores the database or proves its final state. Do not merge this standalone
Compose file with that legacy Compose file.

`freeze.py` accepts only binary SHA-256
`ff922c09b9099c5b09bc8eb4a99a6efa82ff86b610aaa4b80b5dbc8f65d340ab`,
measured in S4 run `39032260950`, attempt 1. It reads all 37 SQL files directly
from Git object `49909f9e32afd617213a05abb5dd4b834859dcc9` and checks 0035.
No binary, DSN, Docker command or SQL is executed. Output must be a new directory;
`package.json` is written last. Existing directories are never overwritten.

```text
python deploy/s4-release/freeze.py --binary /path/to/una-migrate --output /new/package
```

The runtime host image is fixed to the same `mysql:8.4.10@sha256:870634c634aae968ea1a93e5c094a14e00c692da2ee9bed956b3dfcc7bd08cb0`
used to host the measured binary in S4. Its entrypoint is overridden: this service
does not start `mysqld`. The separate target DB container is a different role.
The new local package is not downloaded from the historical run; its binary hash
is compared to that run's recorded identity. Preserve the actual local build
receipt alongside this package; it must not be called a historical artifact.

Before any separately authorized execution, verify every package file against
`package.json`, the binary execute bit on Linux, and the approved runtime image's
actual digest/platform. The Compose host runtime is pinned to the same digest;
changing that runtime requires a new verified candidate. Set an absolute
`MIGRATOR_PACKAGE_DIR`, explicit existing `MIGRATOR_NETWORK` containing only the
approved DB target, and dedicated `MIGRATOR_MYSQL_DSN` via private environment.
The service executes only `/release/migrator -dir /release/only35`; old
image binaries and `/app/migrations` cannot substitute for this mount.

The full `migrations/` directory is retained for manifest auditing; `only35/`
contains one byte-identical copy of 0035 and is the only execution directory.
Before separately authorized execution, read-only target checks must verify all
36 prerequisites and their checksums, migration attempts, and actual schema.
Missing prerequisites, incomplete attempts or unexplained structure must block
execution. This Compose service does not implement those production-state gates;
it must not be used as a full-chain bootstrap or as an automatic release gate.

The receipt is an audit record, not a signature or automatic authorization gate.
The standalone Compose interface does not verify package hashes itself. Keep the
verified package immutable between verification and execution. Runtime image,
network, DSN identity and final application/schema pairing still require target
validation; a matching binary hash does not prove those properties.

Offline contract tests: `python -B -m unittest discover -s deploy/s4-release -p test_freeze.py -v`.
No installer integration, CI dispatch or production operation is included.
