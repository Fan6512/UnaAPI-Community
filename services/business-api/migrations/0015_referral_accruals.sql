-- UnaAPI referral accruals (MySQL 8+)
-- Batch 2 只创建待结算返利池；消费释放、推广余额和代理佣金留给后续批次。

INSERT INTO referral_rules (
  id, version, user_rebate_rate_bps, agent_rebate_rate_bps, promo_max_discount_bps,
  withdraw_min_amount, withdraw_fee_type, withdraw_fee_fixed, withdraw_fee_rate_bps,
  default_payout_method, settlement_delay_days, daily_withdraw_count_limit,
  daily_withdraw_amount_limit, manual_review_threshold, status, effective_from,
  created_by, created_at, updated_at
)
SELECT
  LOWER(REPLACE(UUID(), '-', '')), 'ref-20260805-001', 500, 1000, 10000,
  100.0000, 'none', 0.0000, 0,
  'alipay_manual', 0, 0,
  0.0000, 0.0000, 'active', UTC_TIMESTAMP(6),
  NULL, UTC_TIMESTAMP(6), UTC_TIMESTAMP(6)
WHERE NOT EXISTS (
  SELECT 1 FROM referral_rules WHERE status = 'active'
);

CREATE TABLE IF NOT EXISTS rebate_accruals (
  id CHAR(32) PRIMARY KEY,
  inviter_user_id CHAR(32) NOT NULL,
  invited_user_id CHAR(32) NOT NULL,
  referral_link_id CHAR(32) NOT NULL,
  source_order_id CHAR(32) NOT NULL,
  source_order_no VARCHAR(64) NOT NULL,
  inviter_role_snapshot ENUM('user','agent') NOT NULL,
  rule_version VARCHAR(32) NOT NULL,
  rate_bps INT UNSIGNED NOT NULL,
  recharge_amount DECIMAL(12,4) NOT NULL,
  eligible_basis_amount DECIMAL(12,4) NOT NULL,
  released_basis_amount DECIMAL(12,4) NOT NULL DEFAULT 0.0000,
  released_rebate_amount DECIMAL(12,4) NOT NULL DEFAULT 0.0000,
  status ENUM('pending','partially_released','released','held','cancelled','reversed') NOT NULL DEFAULT 'pending',
  hold_reason VARCHAR(255) NULL,
  idempotency_key VARCHAR(96) NOT NULL,
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
  UNIQUE KEY uk_rebate_accruals_idempotency (idempotency_key),
  UNIQUE KEY uk_rebate_accruals_source_order (source_order_id),
  KEY idx_rebate_accruals_inviter_status (inviter_user_id, status, created_at, id),
  KEY idx_rebate_accruals_invited_status (invited_user_id, status, created_at, id),
  CONSTRAINT fk_rebate_accruals_inviter FOREIGN KEY (inviter_user_id) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT fk_rebate_accruals_invited FOREIGN KEY (invited_user_id) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT fk_rebate_accruals_link FOREIGN KEY (referral_link_id) REFERENCES referral_links(id) ON DELETE RESTRICT,
  CONSTRAINT fk_rebate_accruals_order FOREIGN KEY (source_order_id) REFERENCES payment_orders(id) ON DELETE RESTRICT,
  CONSTRAINT fk_rebate_accruals_rule FOREIGN KEY (rule_version) REFERENCES referral_rules(version) ON DELETE RESTRICT,
  CONSTRAINT chk_rebate_accruals_rate CHECK (rate_bps <= 10000),
  CONSTRAINT chk_rebate_accruals_amounts CHECK (
    recharge_amount >= 0
    AND eligible_basis_amount >= 0
    AND released_basis_amount >= 0
    AND released_rebate_amount >= 0
    AND released_basis_amount <= eligible_basis_amount
  )
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
