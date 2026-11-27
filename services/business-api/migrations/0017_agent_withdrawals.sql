-- UnaAPI agent withdrawals (MySQL 8+)
-- 代理提现只记录人工申请、冻结、审核和打款确认；不接自动打款通道。

CREATE TABLE IF NOT EXISTS agent_withdrawal_requests (
  id CHAR(32) PRIMARY KEY,
  user_id CHAR(32) NOT NULL,
  amount DECIMAL(12,4) NOT NULL,
  fee_amount DECIMAL(12,4) NOT NULL DEFAULT 0.0000,
  net_amount DECIMAL(12,4) NOT NULL,
  payout_method ENUM('alipay_manual','wechat_manual','bank_manual') NOT NULL,
  payee_display_name VARCHAR(64) NOT NULL,
  payee_account_masked VARCHAR(128) NOT NULL,
  payee_encrypted_ref VARCHAR(128) NOT NULL,
  status ENUM('pending_review','approved','rejected','paid') NOT NULL DEFAULT 'pending_review',
  rule_version_snapshot VARCHAR(32) NOT NULL,
  min_amount_snapshot DECIMAL(12,4) NOT NULL DEFAULT 0.0000,
  review_by CHAR(32) NULL,
  review_at DATETIME(6) NULL,
  review_reason VARCHAR(255) NULL,
  paid_by CHAR(32) NULL,
  paid_at DATETIME(6) NULL,
  payment_proof_summary VARCHAR(255) NULL,
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
  KEY idx_agent_withdrawal_requests_user_created (user_id, created_at, id),
  KEY idx_agent_withdrawal_requests_status_created (status, created_at, id),
  KEY idx_agent_withdrawal_requests_review_by (review_by, review_at),
  KEY idx_agent_withdrawal_requests_paid_by (paid_by, paid_at),
  CONSTRAINT fk_agent_withdrawal_requests_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT fk_agent_withdrawal_requests_review_by FOREIGN KEY (review_by) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT fk_agent_withdrawal_requests_paid_by FOREIGN KEY (paid_by) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT fk_agent_withdrawal_requests_rule FOREIGN KEY (rule_version_snapshot) REFERENCES referral_rules(version) ON DELETE RESTRICT,
  CONSTRAINT chk_agent_withdrawal_requests_amounts CHECK (
    amount > 0
    AND fee_amount >= 0
    AND net_amount > 0
    AND amount = fee_amount + net_amount
    AND min_amount_snapshot >= 0
  ),
  CONSTRAINT chk_agent_withdrawal_requests_payee_not_blank CHECK (
    payee_display_name <> ''
    AND payee_account_masked <> ''
    AND payee_encrypted_ref <> ''
  )
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
