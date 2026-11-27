-- Settlement 每轮只取每个用户最老的一条未结算事实，避免单个异常用户独占队列。
ALTER TABLE request_logs
  ADD KEY idx_request_logs_unbilled_user_created (is_billed,user_id,created_at,id);
-- Billing ingest owns durable cursors and recoverable hold rows. Request facts
-- remain in request_logs; settlement never reads billing_ingest_hold.
CREATE TABLE IF NOT EXISTS billing_ingest_state (
  source VARCHAR(64) PRIMARY KEY,
  watermark_created_at DATETIME(6) NULL,
  watermark_id VARCHAR(64) NULL,
  overlap_seconds INT UNSIGNED NOT NULL DEFAULT 300,
  last_success_at DATETIME(6) NULL,
  last_sweep_at DATETIME(6) NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  CONSTRAINT chk_billing_ingest_overlap CHECK (overlap_seconds BETWEEN 1 AND 86400)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE IF NOT EXISTS billing_ingest_hold (
  id CHAR(32) PRIMARY KEY,
  newapi_log_id VARCHAR(64) NOT NULL,
  reason_code ENUM('unattributed','alias_missing','channel_missing','pricing_missing','capabilities_missing','malformed') NOT NULL,
  redacted_payload JSON NOT NULL,
  newapi_token_id VARCHAR(64) NULL,
  upstream_model VARCHAR(150) NULL,
  attempt_count INT UNSIGNED NOT NULL DEFAULT 0,
  next_retry_at DATETIME(6) NULL,
  resolved_at DATETIME(6) NULL,
  dead_lettered_at DATETIME(6) NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  UNIQUE KEY uk_billing_ingest_hold_log (newapi_log_id),
  KEY idx_billing_ingest_hold_retry (resolved_at,dead_lettered_at,next_retry_at),
  KEY idx_billing_ingest_hold_reason (reason_code,created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
