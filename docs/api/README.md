# API documentation index

The API documents describe public source-level contracts and the intended browser/server boundary.

| Topic | Document | Scope |
| --- | --- | --- |
| Model publication | [model-admin-publication.md](model-admin-publication.md) | Admin publication request and validation contract |
| Model serving controls | [model-serving-control.md](model-serving-control.md) | Serving state, retry, and concurrency semantics |
| Billing ingest status | [billing-ingest-status.md](billing-ingest-status.md) | Read-only billing-ingest status response |
| WeChat authentication UI | [wechat-auth-ui-contract.md](wechat-auth-ui-contract.md) | Login and account-binding UI contract |

Browser clients should use the same-origin application BFF. Server-only credentials and upstream responses must not be returned to browser clients.
