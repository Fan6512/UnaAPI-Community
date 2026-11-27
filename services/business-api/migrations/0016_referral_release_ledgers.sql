-- UnaAPI referral release ledgers (MySQL 8+)
-- 真实消费结算后，按一层返利把余额释放到推广余额或代理佣金账本。

CREATE TABLE IF NOT EXISTS rebate_release_events (
  id CHAR(32) PRIMARY KEY,
  accrual_id CHAR(32) NOT NULL,
  inviter_user_id CHAR(32) NOT NULL,
  invited_user_id CHAR(32) NOT NULL,
  source_request_id CHAR(32) NOT NULL,
  source_newapi_log_id VARCHAR(64) NOT NULL,
  transaction_no VARCHAR(128) NOT NULL,
  destination ENUM('promo','commission') NOT NULL,
  basis_amount DECIMAL(12,4) NOT NULL,
  rebate_amount DECIMAL(12,4) NOT NULL,
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  UNIQUE KEY uk_rebate_release_events_transaction (transaction_no),
  UNIQUE KEY uk_rebate_release_events_source_accrual (source_newapi_log_id, accrual_id),
  KEY idx_rebate_release_events_inviter_created (inviter_user_id, created_at, id),
  CONSTRAINT fk_rebate_release_events_accrual FOREIGN KEY (accrual_id) REFERENCES rebate_accruals(id) ON DELETE RESTRICT,
  CONSTRAINT fk_rebate_release_events_inviter FOREIGN KEY (inviter_user_id) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT fk_rebate_release_events_invited FOREIGN KEY (invited_user_id) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT fk_rebate_release_events_request FOREIGN KEY (source_request_id) REFERENCES request_logs(id) ON DELETE RESTRICT,
  CONSTRAINT chk_rebate_release_events_amounts CHECK (basis_amount > 0 AND rebate_amount >= 0 AND rebate_amount <= basis_amount)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE IF NOT EXISTS promo_accounts (
  user_id CHAR(32) PRIMARY KEY,
  balance DECIMAL(12,4) NOT NULL DEFAULT 0.0000,
  expired_amount DECIMAL(12,4) NOT NULL DEFAULT 0.0000,
  reversed_amount DECIMAL(12,4) NOT NULL DEFAULT 0.0000,
  version BIGINT UNSIGNED NOT NULL DEFAULT 1,
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
  CONSTRAINT fk_promo_accounts_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT chk_promo_accounts_non_negative CHECK (balance >= 0 AND expired_amount >= 0 AND reversed_amount >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE IF NOT EXISTS promo_ledger_entries (
  id CHAR(32) PRIMARY KEY,
  user_id CHAR(32) NOT NULL,
  type ENUM('release','spend','expire','reverse') NOT NULL,
  amount DECIMAL(12,4) NOT NULL,
  balance_after DECIMAL(12,4) NOT NULL,
  related_release_id CHAR(32) NULL,
  related_request_id CHAR(32) NULL,
  transaction_no VARCHAR(128) NOT NULL,
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  UNIQUE KEY uk_promo_ledger_entries_transaction (transaction_no),
  KEY idx_promo_ledger_entries_user_created (user_id, created_at, id),
  CONSTRAINT fk_promo_ledger_entries_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT fk_promo_ledger_entries_release FOREIGN KEY (related_release_id) REFERENCES rebate_release_events(id) ON DELETE RESTRICT,
  CONSTRAINT chk_promo_ledger_entries_amounts CHECK (amount >= 0 AND balance_after >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE IF NOT EXISTS agent_commission_accounts (
  user_id CHAR(32) PRIMARY KEY,
  pending_amount DECIMAL(12,4) NOT NULL DEFAULT 0.0000,
  available_amount DECIMAL(12,4) NOT NULL DEFAULT 0.0000,
  frozen_amount DECIMAL(12,4) NOT NULL DEFAULT 0.0000,
  paid_amount DECIMAL(12,4) NOT NULL DEFAULT 0.0000,
  reversed_amount DECIMAL(12,4) NOT NULL DEFAULT 0.0000,
  version BIGINT UNSIGNED NOT NULL DEFAULT 1,
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
  CONSTRAINT fk_agent_commission_accounts_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT chk_agent_commission_accounts_non_negative CHECK (pending_amount >= 0 AND available_amount >= 0 AND frozen_amount >= 0 AND paid_amount >= 0 AND reversed_amount >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE IF NOT EXISTS agent_commission_entries (
  id CHAR(32) PRIMARY KEY,
  user_id CHAR(32) NOT NULL,
  type ENUM('release','freeze','unfreeze','payout','reverse') NOT NULL,
  bucket ENUM('pending','available','frozen','paid') NOT NULL,
  amount DECIMAL(12,4) NOT NULL,
  pending_after DECIMAL(12,4) NOT NULL,
  available_after DECIMAL(12,4) NOT NULL,
  frozen_after DECIMAL(12,4) NOT NULL,
  paid_after DECIMAL(12,4) NOT NULL,
  related_release_id CHAR(32) NULL,
  related_request_id CHAR(32) NULL,
  transaction_no VARCHAR(128) NOT NULL,
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  UNIQUE KEY uk_agent_commission_entries_transaction (transaction_no),
  KEY idx_agent_commission_entries_user_created (user_id, created_at, id),
  CONSTRAINT fk_agent_commission_entries_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT fk_agent_commission_entries_release FOREIGN KEY (related_release_id) REFERENCES rebate_release_events(id) ON DELETE RESTRICT,
  CONSTRAINT chk_agent_commission_entries_amounts CHECK (
    amount >= 0
    AND pending_after >= 0
    AND available_after >= 0
    AND frozen_after >= 0
    AND paid_after >= 0
  )
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
