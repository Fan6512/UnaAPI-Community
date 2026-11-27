-- UnaAPI 管理端共享基础（MySQL 8+）
-- 只新增管理安全、审计、风险处置、价格修订与渠道元数据；
-- 不改变用户钱包、历史请求价格快照、ChannelMirror outbox 或 API Key delivery owner。

CREATE TABLE IF NOT EXISTS admin_mfa_credentials (
  user_id CHAR(32) PRIMARY KEY,
  status ENUM('pending','active','disabled') NOT NULL DEFAULT 'pending',
  secret_envelope JSON NOT NULL,
  secret_kek_version VARCHAR(32) NOT NULL,
  secret_fingerprint CHAR(64) NOT NULL,
  last_accepted_timestep BIGINT NULL,
  recovery_generation INT UNSIGNED NOT NULL DEFAULT 1,
  version BIGINT UNSIGNED NOT NULL DEFAULT 1,
  enabled_at TIMESTAMP NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  KEY idx_admin_mfa_status (status, updated_at),
  CONSTRAINT fk_admin_mfa_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT chk_admin_mfa_version CHECK (version >= 1),
  CONSTRAINT chk_admin_mfa_generation CHECK (recovery_generation >= 1)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE IF NOT EXISTS admin_recovery_codes (
  id CHAR(32) PRIMARY KEY,
  user_id CHAR(32) NOT NULL,
  generation INT UNSIGNED NOT NULL,
  code_hash CHAR(64) NOT NULL,
  used_at TIMESTAMP NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  UNIQUE KEY uk_admin_recovery_code (user_id, generation, code_hash),
  KEY idx_admin_recovery_unused (user_id, generation, used_at),
  CONSTRAINT fk_admin_recovery_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT chk_admin_recovery_generation CHECK (generation >= 1)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

ALTER TABLE audit_logs
  ADD COLUMN actor_role ENUM('operator','admin','system') NULL AFTER actor_user_id,
  ADD COLUMN reason VARCHAR(500) NULL AFTER resource_id,
  ADD COLUMN idempotency_key VARCHAR(128) NULL AFTER reason,
  ADD COLUMN outcome ENUM('succeeded','rejected','failed') NOT NULL DEFAULT 'succeeded' AFTER idempotency_key,
  ADD COLUMN resource_version BIGINT UNSIGNED NULL AFTER outcome,
  ADD KEY idx_audit_idempotency (actor_user_id, idempotency_key);

ALTER TABLE risk_events
  ADD COLUMN status ENUM('open','in_review','resolved','dismissed') NOT NULL DEFAULT 'open' AFTER action_taken,
  ADD COLUMN version BIGINT UNSIGNED NOT NULL DEFAULT 1 AFTER status,
  ADD COLUMN assigned_to CHAR(32) NULL AFTER version,
  ADD COLUMN resolved_by CHAR(32) NULL AFTER assigned_to,
  ADD COLUMN resolved_at TIMESTAMP NULL AFTER resolved_by,
  ADD COLUMN resolution JSON NULL AFTER resolved_at,
  ADD KEY idx_risk_events_queue (status, risk_level, created_at),
  ADD KEY idx_risk_events_assignee (assigned_to, status, created_at),
  ADD CONSTRAINT fk_risk_events_assigned_to FOREIGN KEY (assigned_to) REFERENCES users(id) ON DELETE RESTRICT,
  ADD CONSTRAINT fk_risk_events_resolved_by FOREIGN KEY (resolved_by) REFERENCES users(id) ON DELETE RESTRICT,
  ADD CONSTRAINT chk_risk_events_version CHECK (version >= 1);

ALTER TABLE model_pricing
  ADD COLUMN revision BIGINT UNSIGNED NOT NULL DEFAULT 1 AFTER status,
  ADD CONSTRAINT chk_model_pricing_revision CHECK (revision >= 1);

CREATE TABLE IF NOT EXISTS model_pricing_revisions (
  id CHAR(32) PRIMARY KEY,
  model VARCHAR(100) NOT NULL,
  revision BIGINT UNSIGNED NOT NULL,
  snapshot JSON NOT NULL,
  changed_by CHAR(32) NULL,
  reason VARCHAR(500) NOT NULL,
  idempotency_key VARCHAR(128) NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  UNIQUE KEY uk_model_pricing_revision (model, revision),
  KEY idx_model_pricing_revision_created (model, created_at),
  KEY idx_model_pricing_revision_actor (changed_by, created_at),
  CONSTRAINT fk_model_pricing_revision_actor FOREIGN KEY (changed_by) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT chk_model_pricing_revision_positive CHECK (revision >= 1)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

INSERT INTO model_pricing_revisions (id, model, revision, snapshot, changed_by, reason, created_at)
SELECT
  LOWER(REPLACE(UUID(), '-', '')),
  model,
  revision,
  JSON_OBJECT(
    'id', id,
    'model', model,
    'display_name', display_name,
    'provider', provider,
    'type', type,
    'pricing_unit', pricing_unit,
    'input_price', input_price,
    'output_price', output_price,
    'unit_price', unit_price,
    'cache_hit_ratio', cache_hit_ratio,
    'cost_input_price', cost_input_price,
    'cost_output_price', cost_output_price,
    'cost_unit_price', cost_unit_price,
    'cost_cache_hit_ratio', cost_cache_hit_ratio,
    'v1_status', v1_status,
    'status', status,
    'revision', revision
  ),
  NULL,
  '0014 基线快照',
  updated_at
FROM model_pricing;

CREATE TABLE IF NOT EXISTS upstream_channels (
  id CHAR(32) PRIMARY KEY,
  name VARCHAR(100) NOT NULL,
  provider VARCHAR(50) NOT NULL,
  adapter_type VARCHAR(50) NOT NULL,
  base_url VARCHAR(500) NOT NULL,
  region VARCHAR(100) NULL,
  settings JSON NOT NULL,
  default_priority INT NOT NULL DEFAULT 100,
  default_weight INT NOT NULL DEFAULT 1,
  status ENUM('active','disabled') NOT NULL DEFAULT 'active',
  desired_version BIGINT UNSIGNED NOT NULL DEFAULT 1,
  synced_version BIGINT UNSIGNED NULL,
  created_by CHAR(32) NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  UNIQUE KEY uk_upstream_channels_name (name),
  KEY idx_upstream_channels_status (status, provider, created_at),
  CONSTRAINT fk_upstream_channels_creator FOREIGN KEY (created_by) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT chk_upstream_channels_weight CHECK (default_weight >= 1),
  CONSTRAINT chk_upstream_channels_version CHECK (desired_version >= 1),
  CONSTRAINT chk_upstream_channels_synced CHECK (synced_version IS NULL OR synced_version <= desired_version)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

ALTER TABLE channel_mappings
  ADD COLUMN channel_id CHAR(32) NULL AFTER id,
  ADD KEY idx_channel_mappings_channel (channel_id, status, model),
  ADD CONSTRAINT fk_channel_mappings_channel FOREIGN KEY (channel_id) REFERENCES upstream_channels(id) ON DELETE RESTRICT;

CREATE TABLE IF NOT EXISTS channel_credentials (
  channel_id CHAR(32) PRIMARY KEY,
  secret_envelope JSON NOT NULL,
  secret_kek_version VARCHAR(32) NOT NULL,
  secret_fingerprint CHAR(64) NOT NULL,
  version BIGINT UNSIGNED NOT NULL DEFAULT 1,
  updated_by CHAR(32) NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  KEY idx_channel_credentials_updated (updated_at),
  CONSTRAINT fk_channel_credentials_channel FOREIGN KEY (channel_id) REFERENCES upstream_channels(id) ON DELETE RESTRICT,
  CONSTRAINT fk_channel_credentials_actor FOREIGN KEY (updated_by) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT chk_channel_credentials_version CHECK (version >= 1)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE IF NOT EXISTS admin_command_receipts (
  id CHAR(32) PRIMARY KEY,
  actor_user_id CHAR(32) NOT NULL,
  command_scope VARCHAR(100) NOT NULL,
  idempotency_key VARCHAR(128) NOT NULL,
  request_hash CHAR(64) NOT NULL,
  resource_type VARCHAR(100) NULL,
  resource_id VARCHAR(100) NULL,
  outcome ENUM('processing','succeeded','failed') NOT NULL DEFAULT 'processing',
  response_json JSON NULL,
  expires_at TIMESTAMP NOT NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  UNIQUE KEY uk_admin_command_idempotency (actor_user_id, command_scope, idempotency_key),
  KEY idx_admin_command_expiry (expires_at),
  KEY idx_admin_command_resource (resource_type, resource_id, created_at),
  CONSTRAINT fk_admin_command_actor FOREIGN KEY (actor_user_id) REFERENCES users(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
