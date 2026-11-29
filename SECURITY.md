# Security Policy

## Supported version

Only the current `main` branch of this repository is supported. This project is a
source preview; no production deployment, hosted service, or long-term release
branch is supported through this repository.

## Reporting a vulnerability privately

Do not open a public issue, pull request, discussion, or chat message for a
suspected vulnerability.

Use GitHub private vulnerability reporting:

1. Open the repository's **Security** tab.
2. Select **Report a vulnerability**.
3. Describe the affected path or commit, the impact, and the minimum steps to
   reproduce.

Private vulnerability reporting must be enabled in the repository settings
before public release; it is part of the release checklist. If the form is not
available, open a public issue that asks the maintainer for a private reporting
channel and contains no vulnerability details, affected paths, or secrets.

Never include a live credential, private key, customer record, or production
data in a report. If a credential may be exposed, revoke or rotate it first and
describe it only by type and location.

Include when possible:

- affected commit or file path;
- vulnerability class and impact;
- reproduction steps or a minimal proof of concept using synthetic data;
- whether the issue is already public;
- a safe contact handle for follow-up.

## What to expect

- Acknowledgement within 7 calendar days.
- Initial triage and severity assessment within 14 calendar days.
- A coordinated disclosure date after a fix or mitigation is available. The
  default target is 90 days from acknowledgement; an actively exploited issue or
  a trivially public exploit may shorten that window.
- Credit in the advisory if you want it.

## Scope

In scope: source code, workflows, scripts, and configuration templates in this
repository, including the authentication, authorization, billing, payment, and
public-export controls implemented here.

Out of scope:

- the NewAPI upstream project; report upstream issues to
  <https://github.com/QuantumNous/new-api>;
- third-party services, model providers, and payment providers;
- any deployment operated by someone else;
- missing hardening headers or best-practice suggestions without a demonstrated
  impact;
- social engineering, physical access, and denial-of-service testing.

Do not test against production systems, real user accounts, or data you do not
own. This repository does not authorize testing of any deployed UnaAPI service.

## Handling exposed secrets

If a secret reaches a commit, treat it as compromised even after a history
rewrite: revoke or rotate it first, then remove it from the current tree and
coordinate history cleanup. Deleting the file in a later commit does not erase
the earlier object, forks, caches, or clones.
