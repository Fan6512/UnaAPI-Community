-- Stop old ingest workers before migration; old binaries cannot preserve this policy.
-- Keep payloads, attempts and dead letters unchanged. Downgrade requires workers stopped.
ALTER TABLE billing_ingest_hold MODIFY COLUMN reason_code ENUM('unattributed','alias_missing','channel_missing','pricing_missing','capabilities_missing','malformed','image_contract_pending') NOT NULL;
