CREATE TABLE IF NOT EXISTS referral_risk_events (
  id CHAR(32) PRIMARY KEY,
  target_type VARCHAR(64) NOT NULL,
  target_id CHAR(32) NOT NULL,
  rule_version VARCHAR(32) NOT NULL,
  reason VARCHAR(255) NOT NULL,
  status ENUM('review_required','held','released','rejected') NOT NULL DEFAULT 'review_required',
  resolved_by CHAR(32) NULL,
  resolved_at DATETIME(6) NULL,
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  KEY idx_referral_risk_events_status_created (status, created_at, id),
  KEY idx_referral_risk_events_target (target_type, target_id, created_at),
  UNIQUE KEY uk_referral_risk_events_target_reason (target_type, target_id, reason),
  CONSTRAINT fk_referral_risk_events_rule FOREIGN KEY (rule_version) REFERENCES referral_rules(version) ON DELETE RESTRICT,
  CONSTRAINT fk_referral_risk_events_actor FOREIGN KEY (resolved_by) REFERENCES users(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE IF NOT EXISTS referral_reversal_records (
  id CHAR(32) PRIMARY KEY,
  target_type VARCHAR(32) NOT NULL,
  target_id CHAR(32) NOT NULL,
  amount DECIMAL(12,4) NOT NULL,
  idempotency_key VARCHAR(128) NOT NULL,
  actor_user_id CHAR(32) NOT NULL,
  reason VARCHAR(255) NOT NULL,
  created_at DATETIME(6) NOT NULL,
  UNIQUE KEY uk_referral_reversal_idempotency (idempotency_key),
  KEY idx_referral_reversal_target (target_type,target_id),
  CONSTRAINT fk_referral_reversal_actor FOREIGN KEY (actor_user_id) REFERENCES users(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE IF NOT EXISTS referral_recovery_records (
  id CHAR(32) PRIMARY KEY, withdrawal_id CHAR(32) NOT NULL, method VARCHAR(32) NOT NULL,
  amount DECIMAL(12,4) NOT NULL, proof_summary VARCHAR(255) NOT NULL, reason VARCHAR(255) NOT NULL,
  actor_user_id CHAR(32) NOT NULL, idempotency_key VARCHAR(128) NOT NULL, created_at DATETIME(6) NOT NULL,
  UNIQUE KEY uk_referral_recovery_withdrawal_method (withdrawal_id, method),
  UNIQUE KEY uk_referral_recovery_idempotency (idempotency_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
