-- Original 0001..0030 stay intact. This upgrade reconstructs only projections
-- whose existing wallet and payment ledger already agree exactly. It does not
-- assign cash eligibility to unknown funds or migrate commission by direct SQL.
-- Run cmd/three-fund-commission-migrate without --apply first; it prints every
-- unsupported category and representative row ID before this migration runs.
-- The guard deliberately fails before the first persistent DDL statement.
CREATE TEMPORARY TABLE migration_0031_guard (
 category VARCHAR(64) NOT NULL,
 unsupported_rows BIGINT NOT NULL,
 CONSTRAINT chk_migration_0031_guard CHECK (unsupported_rows = 0)
);

INSERT INTO migration_0031_guard(category,unsupported_rows)
SELECT 'credited_order_evidence',COUNT(*)
FROM payment_orders p
WHERE p.status='credited' AND (
 p.transaction_id IS NULL OR p.transaction_id='' OR p.paid_at IS NULL OR p.credited_at IS NULL
 OR p.payment_method NOT IN ('alipay','wechat')
 OR (SELECT COUNT(*) FROM transactions t WHERE t.related_order_id=p.id AND t.type='recharge')<>1
 OR (SELECT COUNT(*) FROM transactions t WHERE t.related_order_id=p.id AND t.type='recharge'
      AND t.user_id=p.user_id AND t.funding_source='payment' AND t.amount=p.amount/100)=0
)
UNION ALL
SELECT 'paid_order_credit_gap',COUNT(*)
FROM payment_orders p
WHERE p.status='paid' AND EXISTS(
 SELECT 1 FROM transactions t WHERE t.related_order_id=p.id AND t.type='recharge'
)
UNION ALL
SELECT 'orphan_payment_funding_entry',COUNT(*)
FROM transactions t
WHERE t.funding_source='payment' AND (
 t.type<>'recharge' OR t.related_order_id IS NULL OR t.related_order_id=''
 OR NOT EXISTS(
  SELECT 1 FROM payment_orders p
  WHERE p.id=t.related_order_id AND p.user_id=t.user_id
    AND p.status='credited' AND p.paid_at IS NOT NULL AND p.credited_at IS NOT NULL
    AND p.transaction_id IS NOT NULL AND p.transaction_id<>''
    AND p.amount/100=t.amount
 )
)
UNION ALL
SELECT 'historical_conversion',COUNT(*) FROM transactions WHERE type='promo_convert'
UNION ALL
SELECT 'spent_or_reversed_recharge_history',COUNT(*)
FROM transactions
WHERE type IN ('consume','freeze','unfreeze','freeze_refund','refund','rebate_reverse')
   OR amount<0 OR rebate_eligible_delta<0 OR rebate_basis_delta<>0
UNION ALL
SELECT 'wallet_recharge_total_mismatch',COUNT(*)
FROM wallets w
WHERE w.rebate_eligible_balance<>(
 SELECT COALESCE(SUM(p.amount/100),0) FROM payment_orders p WHERE p.user_id=w.user_id AND p.status='credited'
)
UNION ALL
SELECT 'wallet_frozen_funds',COUNT(*) FROM wallets WHERE freeze_balance<>0
UNION ALL
SELECT 'wallet_total_out_of_range',COUNT(*) FROM wallets
WHERE balance<0 OR promo_balance<0 OR freeze_balance<0
   OR balance+promo_balance+freeze_balance>99999999.9999
UNION ALL
SELECT 'settled_daily_funding_gap',COUNT(*)
FROM referral_daily_settlements d
WHERE d.status='settled' AND d.rebate_applied>0 AND (
 (SELECT COALESCE(SUM(t.amount),0) FROM transactions t
  WHERE t.user_id=d.inviter_user_id AND t.type='promo_credit'
    AND t.transaction_no LIKE CONCAT('referral:credit:',d.id,':%'))
 +
 (SELECT COALESCE(SUM(e.amount),0) FROM agent_commission_entries e
  WHERE e.user_id=d.inviter_user_id AND e.type='release'
    AND e.related_daily_settlement_id=d.id)
 <>d.rebate_applied
)
UNION ALL
SELECT 'unresolved_daily_settlement',COUNT(*) FROM referral_daily_settlements WHERE status<>'settled'
UNION ALL
SELECT 'unresolved_commission_owner',COUNT(*) FROM agent_commission_accounts
WHERE pending_amount<>0 OR frozen_amount<>0
UNION ALL
SELECT 'commission_ledger_mismatch',COUNT(*)
FROM agent_commission_accounts a
WHERE a.available_amount<>0 AND NOT EXISTS(
 SELECT 1 FROM agent_commission_entries e
 WHERE e.user_id=a.user_id
   AND e.pending_after=a.pending_amount
   AND e.available_after=a.available_amount
   AND e.frozen_after=a.frozen_amount
   AND e.paid_after=a.paid_amount
   AND NOT EXISTS(
    SELECT 1 FROM agent_commission_entries later
    WHERE later.user_id=e.user_id
      AND (later.created_at>e.created_at OR (later.created_at=e.created_at AND later.id>e.id))
   )
)
UNION ALL
SELECT 'unresolved_legacy_withdrawal',COUNT(*) FROM agent_withdrawal_requests
WHERE status IN ('pending_review','approved');

DROP TEMPORARY TABLE migration_0031_guard;

ALTER TABLE referral_daily_settlements DROP CHECK chk_referral_daily_settlement_amounts,
 ADD CONSTRAINT chk_referral_daily_settlement_amounts CHECK(rebate_target>=0 AND rebate_applied>=0 AND pending_delta>=0 AND rebate_applied<=rebate_target);
ALTER TABLE wallets
 ADD COLUMN recharge_frozen_balance DECIMAL(12,4) NOT NULL DEFAULT 0,
 ADD COLUMN promo_frozen_balance DECIMAL(12,4) NOT NULL DEFAULT 0,
 ADD CONSTRAINT chk_wallet_source_frozen CHECK (recharge_frozen_balance>=0 AND promo_frozen_balance>=0 AND recharge_frozen_balance+promo_frozen_balance<=freeze_balance);

ALTER TABLE transactions
 MODIFY COLUMN type ENUM('recharge','consume','freeze','unfreeze','freeze_refund','refund','adjust','promo_credit','promo_convert','rebate_reverse','outflow') NOT NULL,
 ADD COLUMN sources JSON NULL,
 ADD COLUMN requested_sources JSON NULL;

ALTER TABLE agent_commission_entries
 MODIFY COLUMN type ENUM('release','freeze','unfreeze','payout','reverse','migration') NOT NULL;

CREATE TABLE payment_order_funds (
 order_id CHAR(32) PRIMARY KEY,
 user_id CHAR(32) NOT NULL,
 credited_amount DECIMAL(12,4) NOT NULL,
 available_amount DECIMAL(12,4) NOT NULL,
 reserved_amount DECIMAL(12,4) NOT NULL DEFAULT 0,
 consumed_amount DECIMAL(12,4) NOT NULL DEFAULT 0,
 withdrawn_amount DECIMAL(12,4) NOT NULL DEFAULT 0,
 refunded_amount DECIMAL(12,4) NOT NULL DEFAULT 0,
 credited_at DATETIME(6) NOT NULL,
 CONSTRAINT fk_payment_funds_order FOREIGN KEY(order_id) REFERENCES payment_orders(id),
 CONSTRAINT chk_payment_funds_conservation CHECK(credited_amount>=0 AND available_amount>=0 AND reserved_amount>=0 AND consumed_amount>=0 AND withdrawn_amount>=0 AND refunded_amount>=0 AND credited_amount=available_amount+reserved_amount+consumed_amount+withdrawn_amount+refunded_amount),
 KEY idx_payment_funds_user(user_id,credited_at,order_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE payment_fund_allocations (
 transaction_no VARCHAR(64) NOT NULL,
 order_id CHAR(32) NOT NULL,
 amount DECIMAL(12,4) NOT NULL,
 resolved_amount DECIMAL(12,4) NOT NULL DEFAULT 0,
 PRIMARY KEY(transaction_no,order_id),
 CONSTRAINT fk_payment_allocation_order FOREIGN KEY(order_id) REFERENCES payment_order_funds(order_id),
 CONSTRAINT chk_payment_allocation_amount CHECK(amount>0 AND resolved_amount>=0 AND resolved_amount<=amount)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- Every credited order reaching this statement has exactly one matching
-- payment recharge transaction, and each wallet's existing eligible projection
-- equals the full order total. No wallet amount is changed here.
INSERT INTO payment_order_funds(order_id,user_id,credited_amount,available_amount,credited_at)
 SELECT p.id,p.user_id,p.amount/100,p.amount/100,p.credited_at
 FROM payment_orders p
 WHERE p.status='credited';

CREATE TABLE payment_outflows (
 id CHAR(32) PRIMARY KEY,
 user_id CHAR(32) NOT NULL,
 kind ENUM('refund','withdrawal') NOT NULL,
 order_id CHAR(32) NULL,
 amount DECIMAL(12,4) NOT NULL,
 sources JSON NOT NULL,
 payment_method ENUM('alipay','wechat') NULL,
 payment_order_no VARCHAR(64) NULL,
 payment_transaction_id VARCHAR(128) NULL,
 status ENUM('reserved','unknown','succeeded','failed') NOT NULL,
 freeze_transaction_id CHAR(32) NOT NULL,
 created_at DATETIME(6) NOT NULL,
 updated_at DATETIME(6) NOT NULL,
 CONSTRAINT chk_payment_outflow_amount CHECK(amount>0),
 CONSTRAINT chk_payment_outflow_route CHECK(
  (kind='refund' AND order_id IS NOT NULL AND payment_method IS NOT NULL AND payment_order_no IS NOT NULL AND payment_transaction_id IS NOT NULL)
  OR (kind='withdrawal' AND order_id IS NULL AND payment_method IS NULL AND payment_order_no IS NULL AND payment_transaction_id IS NULL)
 ),
 KEY idx_payment_outflow_user(user_id,created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE three_fund_commission_migrations (
 user_id CHAR(32) PRIMARY KEY,
 amount DECIMAL(12,4) NOT NULL,
 wallet_transaction_id CHAR(32) NOT NULL,
 commission_entry_id CHAR(32) NOT NULL,
 transaction_no VARCHAR(64) NOT NULL,
 migrated_at DATETIME(6) NOT NULL,
 CONSTRAINT fk_three_fund_migration_user FOREIGN KEY(user_id) REFERENCES users(id),
 CONSTRAINT fk_three_fund_migration_wallet_tx FOREIGN KEY(wallet_transaction_id) REFERENCES transactions(id),
 CONSTRAINT fk_three_fund_migration_commission_entry FOREIGN KEY(commission_entry_id) REFERENCES agent_commission_entries(id),
 CONSTRAINT chk_three_fund_migration_amount CHECK(amount>0),
 UNIQUE KEY uk_three_fund_migration_transaction(transaction_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
