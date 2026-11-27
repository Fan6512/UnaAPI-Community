-- Batch 3 / 3.3: manual review must preserve the real recomputation facts.
-- Historical rows and money effects are not rewritten by this migration.
ALTER TABLE referral_daily_settlements
  DROP CHECK chk_referral_daily_settlement_amounts,
  ADD CONSTRAINT chk_referral_daily_settlement_amounts CHECK (
    rebate_target >= 0
    AND rebate_applied >= 0
    AND pending_delta >= 0
    AND (
      status = 'manual_review'
      OR (basis_total >= 0 AND rebate_applied <= rebate_target)
    )
  );
