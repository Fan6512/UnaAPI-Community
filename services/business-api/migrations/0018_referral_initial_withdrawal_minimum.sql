-- 为已执行早期迁移的环境补齐首版人工提现最低额。
-- 仅修复 2026-08-05 初始规则，后续规则必须通过版本化管理创建。
UPDATE referral_rules
SET withdraw_min_amount = 100.0000,
    updated_at = UTC_TIMESTAMP(6)
WHERE version = 'ref-20260805-001'
  AND withdraw_min_amount = 0.0000;
