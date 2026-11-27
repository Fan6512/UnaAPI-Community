-- Support event-type-scoped workers while preserving ordered retry dispatch.
CREATE INDEX idx_outbox_event_dispatch
  ON outbox_events (event_type, status, available_at, created_at);
