# Payment implementation notes

This document summarizes source-level payment design. It is not a production-readiness statement and does not contain merchant credentials or provider account details.

## Core design

- Payment operations use integer minor units for monetary amounts; floating-point values must not be used for settlement arithmetic.
- Orders move through explicit states such as `pending`, `paid`, and `credited`.
- Callback handling and active order queries converge on the same idempotent settlement path.
- Wallet crediting is protected by stable transaction identities and database transaction boundaries.
- Provider callbacks must be authenticated using the provider's documented signature-verification and payload-decryption mechanisms.
- Order ownership is checked before cancellation or status-changing operations.
- Provider credentials and private certificates are supplied from external secret storage or local files; they are never committed to the repository.

## Validation boundaries

Unit tests can validate state transitions, idempotency, and error handling. Resource tests validate database behavior. External provider sandbox or low-value live tests require separately authorized test accounts and must not expose credentials or personal payment data.

A passing source build or unit test does not certify provider onboarding, merchant settlement, callback delivery, reconciliation, or production operation.
