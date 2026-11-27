-- Billing foundation: pricing catalog, capability matrix, channel mapping
-- authority, and idempotent usage log (MySQL 8+).
-- Selling prices drive user billing; NewAPI quota stays a dimensionless cost
-- audit value and never enters the wallet. No seed rows: the V1 model list
-- must come from the Phase 0 admission output only.

CREATE TABLE IF NOT EXISTS model_pricing (
  id CHAR(32) PRIMARY KEY,
  model VARCHAR(100) NOT NULL,
  display_name VARCHAR(100) NOT NULL,
  provider VARCHAR(50) NOT NULL,
  type ENUM('text','image','video','embedding','audio','rerank','moderation') NOT NULL,
  pricing_unit ENUM('per_token','per_image','per_second','per_request') NOT NULL,
  input_price DECIMAL(10,6) NULL,
  output_price DECIMAL(10,6) NULL,
  unit_price DECIMAL(10,6) NULL,
  cache_hit_ratio DECIMAL(6,4) NOT NULL DEFAULT 1.0000,
  cost_input_price DECIMAL(10,6) NULL,
  cost_output_price DECIMAL(10,6) NULL,
  cost_unit_price DECIMAL(10,6) NULL,
  cost_cache_hit_ratio DECIMAL(6,4) NULL,
  v1_status ENUM('candidate','enabled','unsupported','blocked_by_poc') NOT NULL DEFAULT 'candidate',
  status ENUM('active','deprecated') NOT NULL DEFAULT 'active',
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  UNIQUE KEY uk_model_pricing_model (model),
  KEY idx_model_pricing_status (status, v1_status),
  CONSTRAINT chk_model_pricing_cache_ratio CHECK (cache_hit_ratio >= 0 AND cache_hit_ratio <= 1),
  CONSTRAINT chk_model_pricing_cost_cache_ratio CHECK (cost_cache_hit_ratio IS NULL OR (cost_cache_hit_ratio >= 0 AND cost_cache_hit_ratio <= 1)),
  CONSTRAINT chk_model_pricing_nonnegative CHECK (
    (input_price IS NULL OR input_price >= 0) AND
    (output_price IS NULL OR output_price >= 0) AND
    (unit_price IS NULL OR unit_price >= 0) AND
    (cost_input_price IS NULL OR cost_input_price >= 0) AND
    (cost_output_price IS NULL OR cost_output_price >= 0) AND
    (cost_unit_price IS NULL OR cost_unit_price >= 0)
  )
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE IF NOT EXISTS model_capabilities (
  id CHAR(32) PRIMARY KEY,
  model VARCHAR(100) NOT NULL,
  supports_vision BOOLEAN NOT NULL DEFAULT FALSE,
  supports_function_calling BOOLEAN NOT NULL DEFAULT FALSE,
  supports_json_mode BOOLEAN NOT NULL DEFAULT FALSE,
  supports_thinking BOOLEAN NOT NULL DEFAULT FALSE,
  supports_streaming BOOLEAN NOT NULL DEFAULT FALSE,
  max_context INT UNSIGNED NOT NULL DEFAULT 0,
  api_format ENUM('openai','custom') NOT NULL DEFAULT 'openai',
  updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  UNIQUE KEY uk_model_capabilities_model (model)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- Business DB is the channel-mapping authority; the NewAPI channel config is
-- a mirror. Per-event sync execution state belongs to outbox_events only
-- (ADR-0003 decision 6): drift is derived from desired_version/synced_version;
-- 本迁移不新增已退役的执行状态列。
CREATE TABLE IF NOT EXISTS channel_mappings (
  id CHAR(32) PRIMARY KEY,
  model VARCHAR(100) NOT NULL,
  channel_name VARCHAR(100) NOT NULL,
  newapi_channel_id BIGINT UNSIGNED NULL,
  upstream_model VARCHAR(150) NOT NULL,
  priority INT NOT NULL DEFAULT 100,
  weight INT NOT NULL DEFAULT 1,
  cost_ratio DECIMAL(6,4) NOT NULL DEFAULT 1.0000,
  status ENUM('active','disabled') NOT NULL DEFAULT 'active',
  desired_version BIGINT UNSIGNED NOT NULL DEFAULT 1,
  synced_version BIGINT UNSIGNED NULL,
  verification_evidence JSON NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  UNIQUE KEY uk_channel_mappings_model_channel (model, channel_name),
  KEY idx_channel_mappings_status_model (status, model),
  CONSTRAINT chk_channel_mappings_cost_ratio CHECK (cost_ratio > 0),
  CONSTRAINT chk_channel_mappings_weight CHECK (weight >= 1),
  CONSTRAINT chk_channel_mappings_synced CHECK (synced_version IS NULL OR synced_version <= desired_version)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- Usage facts with price snapshots. newapi_log_id UNIQUE is the idempotency
-- backbone for overlapping /api/log pulls; is_billed flips false->true once
-- via CAS and never reopens. Error fields are redacted summaries and must
-- never contain raw keys, credentials, or upstream bodies.
CREATE TABLE IF NOT EXISTS request_logs (
  id CHAR(32) PRIMARY KEY,
  newapi_log_id VARCHAR(64) NOT NULL,
  user_id CHAR(32) NOT NULL,
  api_key_id CHAR(32) NOT NULL,
  newapi_token_id VARCHAR(64) NULL,
  model VARCHAR(100) NOT NULL,
  upstream_model VARCHAR(100) NULL,
  channel_id BIGINT UNSIGNED NULL,
  channel_name VARCHAR(100) NULL,
  provider VARCHAR(50) NULL,
  request_type ENUM('chat','image','video','embedding','audio_speech','audio_transcription','rerank','moderation','other') NOT NULL,
  prompt_tokens INT UNSIGNED NULL,
  cached_prompt_tokens INT UNSIGNED NULL,
  uncached_prompt_tokens INT UNSIGNED NULL,
  completion_tokens INT UNSIGNED NULL,
  image_count INT UNSIGNED NULL,
  input_price_snapshot DECIMAL(10,6) NULL,
  cached_input_price_snapshot DECIMAL(10,6) NULL,
  output_price_snapshot DECIMAL(10,6) NULL,
  unit_price_snapshot DECIMAL(10,6) NULL,
  cost DECIMAL(12,6) NOT NULL DEFAULT 0,
  upstream_cost DECIMAL(12,6) NULL,
  gross_margin DECIMAL(12,6) NULL,
  newapi_quota DECIMAL(18,6) NULL,
  is_billed BOOLEAN NOT NULL DEFAULT FALSE,
  billed_at TIMESTAMP NULL,
  latency_ms INT UNSIGNED NOT NULL DEFAULT 0,
  status ENUM('success','failed','timeout') NOT NULL,
  error_code VARCHAR(64) NULL,
  error_message VARCHAR(255) NULL,
  prompt_hash VARCHAR(64) NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  UNIQUE KEY uk_request_logs_newapi_log (newapi_log_id),
  KEY idx_request_logs_user_created (user_id, created_at, id),
  KEY idx_request_logs_key_created (api_key_id, created_at, id),
  KEY idx_request_logs_billed_created (is_billed, created_at),
  CONSTRAINT fk_request_logs_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT fk_request_logs_api_key FOREIGN KEY (api_key_id) REFERENCES api_keys(id) ON DELETE RESTRICT,
  CONSTRAINT chk_request_logs_cost_nonnegative CHECK (cost >= 0),
  CONSTRAINT chk_request_logs_cached_bounded CHECK (
    cached_prompt_tokens IS NULL OR prompt_tokens IS NULL OR cached_prompt_tokens <= prompt_tokens
  )
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
