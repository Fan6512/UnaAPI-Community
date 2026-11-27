-- Version user status/provisioning snapshots used by the fail-closed OpenResty gate.
ALTER TABLE users
  ADD COLUMN gateway_state_version BIGINT UNSIGNED NOT NULL DEFAULT 1 AFTER token_version;