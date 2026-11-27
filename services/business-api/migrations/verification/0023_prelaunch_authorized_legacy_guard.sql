-- Read-only aggregate guard for the exact 25-migration 0023 business schema.
SELECT 'users' metric,COUNT(*) row_count,'0' amount,'rows' unit FROM users
UNION ALL SELECT 'api_keys',COUNT(*),'0','rows' FROM api_keys
UNION ALL SELECT 'wallets',COUNT(*),'0','rows' FROM wallets
UNION ALL SELECT 'wallet_balance',COUNT(*),CAST(COALESCE(SUM(balance),0) AS CHAR),'CNY' FROM wallets
UNION ALL SELECT 'wallet_frozen',COUNT(*),CAST(COALESCE(SUM(freeze_balance),0) AS CHAR),'CNY' FROM wallets
UNION ALL SELECT 'wallet_promo',COUNT(*),CAST(COALESCE(SUM(balance),0) AS CHAR),'CNY' FROM promo_accounts
UNION ALL SELECT 'wallet_recharge_frozen',0,'0','CNY'
UNION ALL SELECT 'wallet_promo_frozen',0,'0','CNY'
UNION ALL SELECT 'transactions',COUNT(*),CAST(COALESCE(SUM(amount),0) AS CHAR),'CNY' FROM transactions
UNION ALL SELECT 'payment_orders',COUNT(*),CAST(COALESCE(SUM(amount),0) AS CHAR),'fen' FROM payment_orders
UNION ALL SELECT 'payment_order_funds',0,'0','CNY'
UNION ALL SELECT 'payment_fund_allocations',0,'0','CNY'
UNION ALL SELECT 'payment_outflows',0,'0','CNY'
UNION ALL SELECT 'request_logs',COUNT(*),CAST(COALESCE(SUM(cost),0) AS CHAR),'CNY' FROM request_logs
UNION ALL SELECT 'referral_profiles',COUNT(*),'0','rows' FROM referral_profiles
UNION ALL SELECT 'referral_links',COUNT(*),'0','rows' FROM referral_links
UNION ALL SELECT 'config.referral_rules',COUNT(*),'0','rows' FROM referral_rules
UNION ALL SELECT 'config.risk_rules',COUNT(*),'0','rows' FROM risk_rules
UNION ALL SELECT 'referral_daily_settlements',0,'0','CNY'
UNION ALL SELECT 'referral_risk_events',COUNT(*),'0','rows' FROM referral_risk_events
UNION ALL SELECT 'referral_reversal_records',COUNT(*),CAST(COALESCE(SUM(amount),0) AS CHAR),'CNY' FROM referral_reversal_records
UNION ALL SELECT 'referral_recovery_records',COUNT(*),CAST(COALESCE(SUM(amount),0) AS CHAR),'CNY' FROM referral_recovery_records
UNION ALL SELECT 'commission_accounts',COUNT(*),CAST(COALESCE(SUM(pending_amount+available_amount+frozen_amount+paid_amount),0) AS CHAR),'CNY' FROM agent_commission_accounts
UNION ALL SELECT 'commission_entries',COUNT(*),CAST(COALESCE(SUM(amount),0) AS CHAR),'CNY' FROM agent_commission_entries
UNION ALL SELECT 'withdrawals',COUNT(*),CAST(COALESCE(SUM(amount),0) AS CHAR),'CNY' FROM agent_withdrawal_requests
UNION ALL SELECT 'three_fund_commission_migrations',0,'0','CNY'
UNION ALL SELECT 'outbox_events',COUNT(*),'0','rows' FROM outbox_events
UNION ALL SELECT 'billing_ingest_state',COUNT(*),'0','rows' FROM billing_ingest_state
UNION ALL SELECT 'billing_ingest_hold',COUNT(*),'0','rows' FROM billing_ingest_hold
UNION ALL SELECT 'risk_events',COUNT(*),'0','rows' FROM risk_events
UNION ALL SELECT 'audit_logs',COUNT(*),'0','rows' FROM audit_logs
UNION ALL SELECT 'signal.gateway_identifiers',COUNT(*),CAST(COALESCE(SUM(amount),0) AS CHAR),'fen' FROM payment_orders WHERE NULLIF(TRIM(transaction_id),'') IS NOT NULL
UNION ALL SELECT 'signal.payment_artifacts',COUNT(*),CAST(COALESCE(SUM(amount),0) AS CHAR),'fen' FROM payment_orders WHERE NULLIF(TRIM(payment_url),'') IS NOT NULL OR NULLIF(TRIM(callback_data),'') IS NOT NULL
UNION ALL SELECT 'signal.withdrawal_paid',COUNT(*),CAST(COALESCE(SUM(amount),0) AS CHAR),'CNY' FROM agent_withdrawal_requests WHERE status='paid' OR paid_at IS NOT NULL OR NULLIF(TRIM(payment_proof_summary),'') IS NOT NULL
UNION ALL SELECT 'signal.outbox_unfinished',COUNT(*),'0','rows' FROM outbox_events WHERE status<>'completed'
UNION ALL SELECT 'legacy.promo_accounts',COUNT(*),CAST(COALESCE(SUM(balance),0) AS CHAR),'CNY' FROM promo_accounts
UNION ALL SELECT 'legacy.promo_ledger_entries',COUNT(*),CAST(COALESCE(SUM(amount),0) AS CHAR),'CNY' FROM promo_ledger_entries
UNION ALL SELECT 'legacy.rebate_accruals',COUNT(*),CAST(COALESCE(SUM(recharge_amount),0) AS CHAR),'CNY' FROM rebate_accruals
UNION ALL SELECT 'legacy.rebate_release_events',COUNT(*),CAST(COALESCE(SUM(rebate_amount),0) AS CHAR),'CNY' FROM rebate_release_events
ORDER BY metric;
