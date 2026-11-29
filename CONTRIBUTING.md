# Contributing to UnaAPI Community

This repository is the community source preview of UnaAPI. It is not a production
deployment guide and does not include operator credentials, private configuration,
or commercial customer data.

## Before you start

- Open an issue before a large change, a new dependency, a schema change, or a
  change to the public export policy.
- Keep one pull request focused on one problem.
- Do not include real credentials, production hostnames, customer records, or
  private operational material in code, tests, fixtures, screenshots, or commit
  messages. Use synthetic values and reserved example domains.
- Report vulnerabilities through the process in [SECURITY.md](SECURITY.md), not
  in a public issue or pull request.

## Development environment

The supported toolchain is Node.js 24, pnpm 11.7.0 (see the root `package.json`),
Go 1.25, and Docker Compose for local dependencies.

```bash
corepack enable
pnpm install --frozen-lockfile
pnpm run dev:site
```

Run the console and admin apps from separate terminals with `pnpm run dev:console`
and `pnpm run dev:admin`. Each app documents its environment in `.env.example`;
copy it to a local file and never commit real values. Backend configuration is
documented in `services/business-api/.env.example`.

## Tests and checks

Run the checks that cover your change before opening a pull request:

```bash
pnpm test
pnpm typecheck:admin
pnpm typecheck:console
pnpm typecheck:site
pnpm build:admin
pnpm build:console
pnpm build:site
```

```bash
cd services/business-api
go test ./... -count=1
```

```bash
python3 scripts/ci/check-public-export.py
python3 -m unittest discover -s scripts/ci -p 'test_public_export.py' -v
```

Resource tests that need MySQL or Redis use the isolated entry points in
`scripts/ci/`. Unit tests passing does not mean integration, end-to-end, or
release acceptance passed. State exactly which checks you ran and which you did
not run.

## Public export rules

- `policies/public-export/allowlist.txt` is the exact admission list for tracked
  files. Every added, renamed, or removed path needs an allowlist update in the
  same pull request.
- Do not commit generated build output, local environment files, logs, database
  dumps, backups, bundles, or private audit material.
- Do not add broad ignore rules, scanner suppressions, or path exceptions to make
  a check pass. A scanner exception must name one rule, one path, and one exact
  value, and must be justified in the pull request.
- Keep third-party copyright notices, license texts, and corresponding-source
  records intact. New third-party code needs its license and notice recorded.

## Pull requests

A pull request should describe:

- the problem and the behavior change;
- the files and public paths affected;
- the checks you ran, with results;
- privacy, license, and rollback impact when relevant.

Use clear commit messages in the imperative mood (for example
`fix(api): reject expired claim tokens`). Avoid force-pushing a branch that is
under review unless the reviewer asks for it.

Changes to `.github/workflows/**`, `policies/public-export/**`,
`scripts/ci/check-public-export.py`, `scripts/ci/check-newapi-bundle.py`,
`SECURITY.md`, or `CONTRIBUTING.md` need owner review.

## Licensing

UnaAPI Community source is licensed under AGPL-3.0-only; see [LICENSE](LICENSE).
By contributing, you agree that your contribution is provided under the same
license. Do not contribute code you cannot license this way. NewAPI-derived
material keeps its own copyright and license notices under
`integrations/new-api/release/licenses/`.
