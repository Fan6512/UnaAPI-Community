-- UnaAPI daily referral and unified promo wallet foundation (MySQL 8+).
-- Batch 1 starts from a disposable empty database; no legacy balance backfill
-- or compatibility view is retained.

ALTER TABLE wallets
  ADD COLUMN promo_balance DECIMAL(12,4) NOT NULL DEFAULT 0.0000 AFTER freeze_balance,
  ADD COLUMN rebate_eligible_balance DECIMAL(12,4) NOT NULL DEFAULT 0.0000 AFTER promo_balance,
  ADD CONSTRAINT chk_wallets_balance_nonnegative CHECK (balance >= 0),
  ADD CONSTRAINT chk_wallets_promo_nonnegative CHECK (promo_balance >= 0),
  ADD CONSTRAINT chk_wallets_eligible_range CHECK (rebate_eligible_balance >= 0 AND rebate_eligible_balance <= balance);

ALTER TABLE transactions
  MODIFY COLUMN type ENUM('recharge','consume','freeze','unfreeze','freeze_refund','refund','adjust','promo_credit','promo_convert','rebate_reverse') NOT NULL,
  ADD COLUMN promo_balance_after DECIMAL(12,4) NOT NULL DEFAULT 0.0000 AFTER freeze_balance_after,
  ADD COLUMN rebate_eligible_balance_after DECIMAL(12,4) NOT NULL DEFAULT 0.0000 AFTER promo_balance_after,
  ADD COLUMN funding_source ENUM('payment','redemption_code','admin_remediation','promo_conversion','admin_adjustment','refund','other') NULL AFTER type,
  ADD COLUMN rebate_eligible_delta DECIMAL(12,4) NOT NULL DEFAULT 0.0000 AFTER funding_source,
  ADD COLUMN rebate_basis_delta DECIMAL(12,4) NOT NULL DEFAULT 0.0000 AFTER rebate_eligible_delta,
  ADD COLUMN rebate_business_date DATE NULL AFTER rebate_basis_delta,
  ADD COLUMN related_transaction_id CHAR(32) NULL AFTER related_log_id,
  ADD KEY idx_transactions_rebate_business_date (user_id, rebate_business_date, created_at, id),
  ADD CONSTRAINT chk_transactions_balance_nonnegative CHECK (balance_after >= 0),
  ADD CONSTRAINT chk_transactions_promo_nonnegative CHECK (promo_balance_after >= 0),
  ADD CONSTRAINT chk_transactions_eligible_range CHECK (rebate_eligible_balance_after >= 0 AND rebate_eligible_balance_after <= balance_after),
  ADD CONSTRAINT chk_transactions_rebate_date CHECK (rebate_basis_delta = 0 OR rebate_business_date IS NOT NULL);

CREATE TABLE referral_daily_settlements (
  id CHAR(32) PRIMARY KEY,
  invited_user_id CHAR(32) NOT NULL,
  inviter_user_id CHAR(32) NOT NULL,
  business_date DATE NOT NULL,
  role_snapshot ENUM('user','agent') NOT NULL,
  destination ENUM('promo','commission') NOT NULL,
  rule_version_snapshot VARCHAR(32) NOT NULL,
  rate_bps_snapshot INT UNSIGNED NOT NULL,
  basis_total DECIMAL(12,4) NOT NULL DEFAULT 0.0000,
  rebate_target DECIMAL(12,4) NOT NULL DEFAULT 0.0000,
  rebate_applied DECIMAL(12,4) NOT NULL DEFAULT 0.0000,
  pending_delta DECIMAL(12,4) NOT NULL DEFAULT 0.0000,
  pending_transaction_no VARCHAR(128) NULL,
  status ENUM('pending','applying','settled','retryable_failed','manual_review') NOT NULL DEFAULT 'pending',
  last_error_code VARCHAR(64) NULL,
  attempt_count INT UNSIGNED NOT NULL DEFAULT 0,
  next_retry_at DATETIME(6) NULL,
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
  UNIQUE KEY uk_referral_daily_settlement_user_date (invited_user_id, business_date),
  UNIQUE KEY uk_referral_daily_settlement_pending_no (pending_transaction_no),
  KEY idx_referral_daily_settlement_inviter_date (inviter_user_id, business_date),
  KEY idx_referral_daily_settlement_status_retry (status, next_retry_at),
  CONSTRAINT fk_referral_daily_settlement_invited FOREIGN KEY (invited_user_id) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT fk_referral_daily_settlement_inviter FOREIGN KEY (inviter_user_id) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT fk_referral_daily_settlement_rule FOREIGN KEY (rule_version_snapshot) REFERENCES referral_rules(version) ON DELETE RESTRICT,
  CONSTRAINT chk_referral_daily_settlement_rate CHECK (rate_bps_snapshot <= 10000),
  CONSTRAINT chk_referral_daily_settlement_amounts CHECK (basis_total >= 0 AND rebate_target >= 0 AND rebate_applied >= 0 AND pending_delta >= 0 AND rebate_applied <= rebate_target),
  CONSTRAINT chk_referral_daily_settlement_pending CHECK ((status = 'applying' AND pending_transaction_no IS NOT NULL) OR status <> 'applying')
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

ALTER TABLE agent_commission_entries
  DROP FOREIGN KEY fk_agent_commission_entries_release,
  DROP COLUMN related_release_id,
  ADD COLUMN related_daily_settlement_id CHAR(32) NULL AFTER paid_after,
  ADD CONSTRAINT fk_agent_commission_entries_daily_settlement FOREIGN KEY (related_daily_settlement_id) REFERENCES referral_daily_settlements(id) ON DELETE RESTRICT;

-- Retire old persistence after dependent foreign keys are removed.
DROP TABLE promo_ledger_entries;
DROP TABLE rebate_release_events;
DROP TABLE promo_accounts;
DROP TABLE rebate_accruals;
