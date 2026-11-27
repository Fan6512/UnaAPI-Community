# Billing ingest status API

`GET /api/v1/admin/billing/ingest-status` exposes the persisted NewAPI billing-ingest watermark to operators.

Browser clients use the Admin BFF route `GET /admin/api/billing/ingest-status`; they must not call the Business API directly.

## Authorization

- Admin authentication is required.
- The principal must have `billing:read`.
- The response uses `Cache-Control: no-store`.

## Response

```json
{
  "data": {
    "source": "newapi",
    "initialized": true,
    "observed_at": "2026-09-01T04:00:00Z",
    "watermark": {
      "created_at": "2026-09-01T03:59:45Z",
      "id": "123456"
    },
    "watermark_age_seconds": 15,
    "last_success_at": "2026-09-01T03:59:58Z",
    "last_success_age_seconds": 2,
    "last_sweep_at": "2026-09-01T03:00:00Z"
  }
}
```

When no state row exists, the endpoint returns HTTP 200 with `initialized: false`. Storage failures return HTTP 503 with a stable error code and no database details.

## Semantics

- `watermark` is the latest persisted `(created_at, id)` cursor processed by the ingest worker.
- `watermark_age_seconds` is its age relative to `observed_at`; it is not an upstream backlog or lag measurement. With no incoming traffic, an old watermark can still be fully caught up.
- `last_success_at` reports the latest successful ingest run, including a run that fetched no new rows.
- Before a price change, operators must compare this watermark with the relevant NewAPI log boundary. This endpoint alone does not prove atomic price-time settlement.
- UI wording must use “已处理至” rather than “已追平至” unless an operator has compared the cursor with the relevant upstream log boundary.

## UI states

- HTTP 200 with `initialized=false`: show “计费水位尚未初始化”; do not present this as caught up.
- HTTP 200 with a watermark: show the cursor id and age; all timestamp/age fields except `source`, `initialized`, and `observed_at` may be absent.
- HTTP 503 with `code=INGEST_STATUS_UNAVAILABLE`: show an explicit unavailable state. Do not silently convert it to `initialized=false`.
