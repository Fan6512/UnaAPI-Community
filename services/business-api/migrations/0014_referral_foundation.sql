-- UnaAPI referral foundation (MySQL 8+)
-- 先落邀请关系、代理标记和审计锚点；返利与提现留给后续批次。

CREATE TABLE IF NOT EXISTS referral_profiles (
  user_id CHAR(32) PRIMARY KEY,
  referral_code VARCHAR(32) NOT NULL,
  role ENUM('user','agent') NOT NULL DEFAULT 'user',
  agent_status ENUM('none','active','paused','revoked') NOT NULL DEFAULT 'none',
  agent_marked_by CHAR(32) NULL,
  agent_marked_at DATETIME(6) NULL,
  agent_paused_reason VARCHAR(255) NULL,
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
  UNIQUE KEY uk_referral_profiles_code (referral_code),
  KEY idx_referral_profiles_role_status (role, agent_status),
  CONSTRAINT fk_referral_profiles_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT fk_referral_profiles_marked_by FOREIGN KEY (agent_marked_by) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT chk_referral_profiles_code_not_blank CHECK (referral_code <> '')
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

INSERT INTO referral_profiles (user_id, referral_code, role, agent_status, agent_marked_by, agent_marked_at, agent_paused_reason, created_at, updated_at)
SELECT u.id, LOWER(REPLACE(UUID(), '-', '')), 'user', 'none', NULL, NULL, NULL, COALESCE(u.created_at, UTC_TIMESTAMP(6)), COALESCE(u.updated_at, UTC_TIMESTAMP(6))
FROM users u
LEFT JOIN referral_profiles p ON p.user_id = u.id
WHERE p.user_id IS NULL;

CREATE TABLE IF NOT EXISTS referral_links (
  id CHAR(32) PRIMARY KEY,
  invited_user_id CHAR(32) NOT NULL,
  inviter_user_id CHAR(32) NOT NULL,
  inviter_role_snapshot ENUM('user','agent') NOT NULL DEFAULT 'user',
  referral_code_snapshot VARCHAR(32) NOT NULL,
  source ENUM('register','admin_correction') NOT NULL DEFAULT 'register',
  status ENUM('active','voided') NOT NULL DEFAULT 'active',
  bound_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  voided_by CHAR(32) NULL,
  voided_at DATETIME(6) NULL,
  void_reason VARCHAR(255) NULL,
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
  UNIQUE KEY uk_referral_links_invited (invited_user_id),
  KEY idx_referral_links_inviter_bound (inviter_user_id, bound_at, id),
  CONSTRAINT fk_referral_links_invited_user FOREIGN KEY (invited_user_id) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT fk_referral_links_inviter_user FOREIGN KEY (inviter_user_id) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT fk_referral_links_voided_by FOREIGN KEY (voided_by) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT chk_referral_links_not_self CHECK (invited_user_id <> inviter_user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE IF NOT EXISTS referral_rules (
  id CHAR(32) PRIMARY KEY,
  version VARCHAR(32) NOT NULL,
  user_rebate_rate_bps INT UNSIGNED NOT NULL DEFAULT 500,
  agent_rebate_rate_bps INT UNSIGNED NOT NULL DEFAULT 1000,
  promo_max_discount_bps INT UNSIGNED NOT NULL DEFAULT 10000,
  withdraw_min_amount DECIMAL(12,4) NOT NULL DEFAULT 0.0000,
  withdraw_fee_type ENUM('none','fixed','rate','fixed_plus_rate') NOT NULL DEFAULT 'none',
  withdraw_fee_fixed DECIMAL(12,4) NOT NULL DEFAULT 0.0000,
  withdraw_fee_rate_bps INT UNSIGNED NOT NULL DEFAULT 0,
  default_payout_method ENUM('alipay_manual','wechat_manual','bank_manual') NOT NULL DEFAULT 'alipay_manual',
  settlement_delay_days INT UNSIGNED NOT NULL DEFAULT 0,
  daily_withdraw_count_limit INT UNSIGNED NOT NULL DEFAULT 0,
  daily_withdraw_amount_limit DECIMAL(12,4) NOT NULL DEFAULT 0.0000,
  manual_review_threshold DECIMAL(12,4) NOT NULL DEFAULT 0.0000,
  status ENUM('draft','active','retired') NOT NULL DEFAULT 'draft',
  effective_from DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  created_by CHAR(32) NULL,
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
  UNIQUE KEY uk_referral_rules_version (version),
  KEY idx_referral_rules_status_effective (status, effective_from),
  CONSTRAINT fk_referral_rules_created_by FOREIGN KEY (created_by) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT chk_referral_rules_user_rate CHECK (user_rebate_rate_bps <= 10000),
  CONSTRAINT chk_referral_rules_agent_rate CHECK (agent_rebate_rate_bps <= 10000),
  CONSTRAINT chk_referral_rules_discount_rate CHECK (promo_max_discount_bps <= 10000),
  CONSTRAINT chk_referral_rules_fee_rate CHECK (withdraw_fee_rate_bps <= 10000)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE IF NOT EXISTS referral_admin_audit_logs (
  id CHAR(32) PRIMARY KEY,
  actor_user_id CHAR(32) NOT NULL,
  action VARCHAR(64) NOT NULL,
  target_type VARCHAR(64) NOT NULL,
  target_id CHAR(32) NOT NULL,
  reason VARCHAR(255) NULL,
  metadata JSON NULL,
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  KEY idx_referral_admin_audit_actor_created (actor_user_id, created_at, id),
  KEY idx_referral_admin_audit_target (target_type, target_id, created_at),
  CONSTRAINT fk_referral_admin_audit_actor FOREIGN KEY (actor_user_id) REFERENCES users(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
