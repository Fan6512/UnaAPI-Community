-- UnaAPI referral default rule (MySQL 8+)
-- Keep the one-person-company default explicit: inviter and agent rebate are both 10%.

UPDATE referral_rules
SET user_rebate_rate_bps = 1000,
    agent_rebate_rate_bps = 1000
WHERE version = 'ref-20260805-001' AND status = 'active';

INSERT INTO referral_rules (
  id, version, user_rebate_rate_bps, agent_rebate_rate_bps, promo_max_discount_bps,
  withdraw_min_amount, withdraw_fee_type, withdraw_fee_fixed, withdraw_fee_rate_bps,
  default_payout_method, settlement_delay_days, daily_withdraw_count_limit,
  daily_withdraw_amount_limit, manual_review_threshold, status, effective_from,
  created_by, created_at, updated_at
)
SELECT
  LOWER(REPLACE(UUID(), '-', '')), 'ref-20260901-001', 1000, 1000, 10000,
  100.0000, 'none', 0.0000, 0,
  'alipay_manual', 0, 0,
  0.0000, 0.0000, 'active', UTC_TIMESTAMP(6),
  NULL, UTC_TIMESTAMP(6), UTC_TIMESTAMP(6)
WHERE NOT EXISTS (SELECT 1 FROM referral_rules WHERE status = 'active');
