package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestMigrationNamesDiscoversOnlyOrderedSQLFiles(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"0010_later.sql", "0009_api_key_async_delivery.sql", "README.md"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("test"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "0008_ignored.sql"), 0o700); err != nil {
		t.Fatal(err)
	}
	names, err := migrationNames(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"0009_api_key_async_delivery.sql", "0010_later.sql"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("unexpected migration order: got %v want %v", names, want)
	}
}

func TestRepositoryMigrationsStayMySQLCompatible(t *testing.T) {
	entries, err := os.ReadDir("../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		content, err := os.ReadFile(filepath.Join("../../migrations", entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		upper := strings.ToUpper(string(content))
		for _, forbidden := range []string{"BIGSERIAL", "COMMENT ON", "JSONB", "NOW()::", "SERIAL PRIMARY KEY"} {
			if strings.Contains(upper, forbidden) {
				t.Errorf("migration %s contains non-MySQL marker %q", entry.Name(), forbidden)
			}
		}
	}
}

func TestMigrationNumberPrefixesDoNotGainUnexpectedDuplicates(t *testing.T) {
	entries, err := os.ReadDir("../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	counts := make(map[string]int)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		prefix := strings.SplitN(entry.Name(), "_", 2)[0]
		counts[prefix]++
	}
	known := map[string]bool{"0014": true, "0015": true, "0020": true}
	for prefix, count := range counts {
		if count > 1 && !known[prefix] {
			t.Errorf("unexpected duplicate migration number prefix %s (%d files)", prefix, count)
		}
	}
}

func TestAdminPermissionsMigrationIsAdditiveAndScoped(t *testing.T) {
	content, err := os.ReadFile("../../migrations/0026_admin_permissions.sql")
	if err != nil {
		t.Fatal(err)
	}
	source := string(content)
	for _, required := range []string{"admin_permissions", "role='viewer'", "fk_admin_permissions_admin", "fk_admin_permissions_granted_by", "PRIMARY KEY (admin_id, permission)"} {
		if !strings.Contains(source, required) {
			t.Errorf("admin permissions migration missing %q", required)
		}
	}
	for _, forbidden := range []string{"DROP TABLE", "DROP DATABASE", "TRUNCATE TABLE"} {
		if strings.Contains(strings.ToUpper(source), forbidden) {
			t.Errorf("admin permissions migration must not contain destructive SQL %q", forbidden)
		}
	}
}

func TestRiskMigrationContainsVersionedAndCompatibleFoundation(t *testing.T) {
	content, err := os.ReadFile("../../migrations/0002_risk_foundation.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(content)
	required := []string{"CREATE TABLE IF NOT EXISTS risk_rules", "rule_key VARCHAR(100)", "version INT UNSIGNED", "supersedes_rule_id", "UNIQUE KEY uk_risk_rules_key_version", "CREATE TABLE IF NOT EXISTS risk_events", "user_id CHAR(32)", "CREATE TABLE IF NOT EXISTS audit_logs", "login_failure_freeze_30m"}
	for _, value := range required {
		if !strings.Contains(sql, value) {
			t.Errorf("migration missing %q", value)
		}
	}
	if strings.Contains(sql, "user_id BIGINT") {
		t.Fatal("risk user_id is incompatible with users.id CHAR(32)")
	}
}

func TestWalletMigrationDefinesAuthoritativeDecimalLedger(t *testing.T) {
	content, err := os.ReadFile("../../migrations/0005_wallet_foundation.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(content)
	required := []string{"CREATE TABLE IF NOT EXISTS wallets", "user_id CHAR(32)", "balance DECIMAL(12,4)", "freeze_balance DECIMAL(12,4)", "version BIGINT UNSIGNED", "UNIQUE KEY uk_wallets_user", "CREATE TABLE IF NOT EXISTS transactions", "transaction_no VARCHAR(64)", "UNIQUE KEY uk_transactions_no", "amount DECIMAL(12,4)", "balance_after DECIMAL(12,4)"}
	for _, value := range required {
		if !strings.Contains(sql, value) {
			t.Errorf("wallet migration missing %q", value)
		}
	}
	if strings.Contains(strings.ToLower(sql), "float") || strings.Contains(strings.ToLower(sql), "double") {
		t.Fatal("wallet authority must not use floating-point money")
	}
}

func TestWalletLedgerStateMigrationSnapshotsBothBalances(t *testing.T) {
	content, err := os.ReadFile("../../migrations/0006_wallet_ledger_state.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(content)
	required := []string{"ALTER TABLE transactions", "balance_scope ENUM('available','frozen','transfer')", "freeze_balance_after DECIMAL(12,4)"}
	for _, value := range required {
		if !strings.Contains(sql, value) {
			t.Errorf("wallet ledger migration missing %q", value)
		}
	}
	if strings.Contains(strings.ToLower(sql), "float") || strings.Contains(strings.ToLower(sql), "double") {
		t.Fatal("wallet ledger snapshots must not use floating-point money")
	}
}

func TestOutboxDispatcherMigrationAddsScopedDispatchIndex(t *testing.T) {
	content, err := os.ReadFile("../../migrations/0007_outbox_dispatcher.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(content)
	for _, value := range []string{"CREATE INDEX idx_outbox_event_dispatch", "event_type, status, available_at, created_at"} {
		if !strings.Contains(sql, value) {
			t.Errorf("outbox dispatcher migration missing %q", value)
		}
	}
}

func TestAPIKeyAsyncDeliveryMigrationDefinesSingleStateOwners(t *testing.T) {
	content, err := os.ReadFile("../../migrations/0009_api_key_async_delivery.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(content)
	required := []string{
		"provision_operation_id CHAR(32)",
		"delivery_status ENUM('not_ready','ready','consumed','expired')",
		"delivery_expires_at TIMESTAMP NULL",
		"delivery_consumed_at TIMESTAMP NULL",
		"last_error_code VARCHAR(64) NULL",
		"last_error VARCHAR(255) NULL",
		"UPDATE api_keys SET provision_operation_id = id",
		"delivery_status = 'consumed'",
		"MODIFY COLUMN status ENUM('pending','active','revocation_pending','revoked')",
		"MODIFY COLUMN key_hash_secure VARCHAR(255) NULL",
		"MODIFY COLUMN key_hash_lookup CHAR(64) NULL",
		"MODIFY COLUMN newapi_token_id VARCHAR(64) NULL",
		"UNIQUE KEY uk_api_keys_provision_operation",
		"UNIQUE KEY uk_api_keys_newapi_token",
		"DROP INDEX idx_api_keys_sync_status",
		"DROP COLUMN sync_status",
		"DROP COLUMN sync_error",
	}
	for _, value := range required {
		if !strings.Contains(sql, value) {
			t.Errorf("API Key async migration missing %q", value)
		}
	}
	lower := strings.ToLower(sql)
	for _, forbidden := range []string{"raw_key", "ciphertext", "encrypted_key"} {
		if strings.Contains(lower, forbidden) {
			t.Errorf("API Key migration must not add secret storage: %s", forbidden)
		}
	}
}

func TestRetiredUserTokenProvisioningMigrationClosesLegacyProducerState(t *testing.T) {
	content, err := os.ReadFile("../../migrations/0011_retire_user_token_provisioning.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(content)
	required := []string{
		"provisioning_status = 'ready'",
		"gateway_state_version = gateway_state_version + 1",
		"provisioning_status IN ('token_pending', 'failed')",
		"event_type = 'newapi.token.provision_requested'",
		"status IN ('pending', 'processing', 'retry')",
	}
	for _, value := range required {
		if !strings.Contains(sql, value) {
			t.Errorf("retirement migration missing %q", value)
		}
	}
	if strings.Contains(sql, "status = 'completed'") {
		t.Fatal("retired events must not be falsified as successfully processed")
	}
}

func TestBillingMigrationDefinesCatalogAndIdempotentUsageLog(t *testing.T) {
	content, err := os.ReadFile("../../migrations/0012_billing_catalog_usage.sql")
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(string(content), "\xef\xbb\xbf") {
		t.Fatal("billing migration must not carry a UTF-8 BOM")
	}
	sql := string(content)
	required := []string{
		"CREATE TABLE IF NOT EXISTS model_pricing",
		"v1_status ENUM('candidate','enabled','unsupported','blocked_by_poc') NOT NULL DEFAULT 'candidate'",
		"cache_hit_ratio DECIMAL(6,4) NOT NULL DEFAULT 1.0000",
		"input_price DECIMAL(10,6) NULL",
		"UNIQUE KEY uk_model_pricing_model (model)",
		"CREATE TABLE IF NOT EXISTS model_capabilities",
		"UNIQUE KEY uk_model_capabilities_model (model)",
		"CREATE TABLE IF NOT EXISTS channel_mappings",
		"desired_version BIGINT UNSIGNED NOT NULL DEFAULT 1",
		"synced_version BIGINT UNSIGNED NULL",
		"UNIQUE KEY uk_channel_mappings_model_channel (model, channel_name)",
		"CREATE TABLE IF NOT EXISTS request_logs",
		"id CHAR(32) PRIMARY KEY",
		"newapi_log_id VARCHAR(64) NOT NULL",
		"UNIQUE KEY uk_request_logs_newapi_log (newapi_log_id)",
		"user_id CHAR(32) NOT NULL",
		"api_key_id CHAR(32) NOT NULL",
		"cost DECIMAL(12,6) NOT NULL DEFAULT 0",
		"newapi_quota DECIMAL(18,6) NULL",
		"is_billed BOOLEAN NOT NULL DEFAULT FALSE",
		"KEY idx_request_logs_billed_created (is_billed, created_at)",
		"CONSTRAINT fk_request_logs_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE RESTRICT",
	}
	for _, value := range required {
		if !strings.Contains(sql, value) {
			t.Errorf("billing migration missing %q", value)
		}
	}
	// Execution state stays owned by outbox_events (ADR-0003): channel
	// mappings must not resurrect the retired sync_status/sync_error columns.
	lower := strings.ToLower(sql)
	for _, forbidden := range []string{"sync_status", "sync_error", "raw_key", "ciphertext", "encrypted_key", "user_id bigint", "insert into model_pricing"} {
		if strings.Contains(lower, forbidden) {
			t.Errorf("billing migration must not contain %q", forbidden)
		}
	}
}

func TestCompatibilityCapabilityClassMigrationFailsClosed(t *testing.T) {
	content, err := os.ReadFile("../../migrations/0025_compatibility_capability_class.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(content)
	for _, value := range []string{
		"ALTER TABLE model_compatibility_checks",
		"ADD COLUMN capability_class",
		"'text_only','vision','tool_calling','vision_tool_calling','unverified'",
		"NOT NULL DEFAULT 'unverified'",
	} {
		if !strings.Contains(sql, value) {
			t.Errorf("compatibility capability migration missing %q", value)
		}
	}
	if strings.Contains(strings.ToLower(sql), "drop ") {
		t.Fatal("compatibility capability migration must be additive")
	}
}

func TestReferralMigrationDefinesProfilesLinksRulesAndAuditLogs(t *testing.T) {
	content, err := os.ReadFile("../../migrations/0014_referral_foundation.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(content)
	required := []string{
		"CREATE TABLE IF NOT EXISTS referral_profiles",
		"UNIQUE KEY uk_referral_profiles_code (referral_code)",
		"CREATE TABLE IF NOT EXISTS referral_links",
		"UNIQUE KEY uk_referral_links_invited (invited_user_id)",
		"CHECK (invited_user_id <> inviter_user_id)",
		"INSERT INTO referral_profiles (user_id, referral_code, role, agent_status, agent_marked_by, agent_marked_at, agent_paused_reason, created_at, updated_at)",
		"CREATE TABLE IF NOT EXISTS referral_rules",
		"promo_max_discount_bps INT UNSIGNED NOT NULL DEFAULT 10000",
		"UNIQUE KEY uk_referral_rules_version (version)",
		"CREATE TABLE IF NOT EXISTS referral_admin_audit_logs",
		"metadata JSON NULL",
	}
	for _, value := range required {
		if !strings.Contains(sql, value) {
			t.Errorf("referral migration missing %q", value)
		}
	}
	lower := strings.ToLower(sql)
	for _, forbidden := range []string{" float", " double"} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("referral migration must not use floating-point money types: %q", forbidden)
		}
	}
}

func TestReferralAccrualMigrationDefinesPendingPoolAndDefaultRule(t *testing.T) {
	content, err := os.ReadFile("../../migrations/0015_referral_accruals.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(content)
	required := []string{
		"INSERT INTO referral_rules",
		"'ref-20260805-001', 500, 1000, 10000",
		"WHERE NOT EXISTS",
		"CREATE TABLE IF NOT EXISTS rebate_accruals",
		"source_order_id CHAR(32) NOT NULL",
		"source_order_no VARCHAR(64) NOT NULL",
		"rule_version VARCHAR(32) NOT NULL",
		"rate_bps INT UNSIGNED NOT NULL",
		"recharge_amount DECIMAL(12,4) NOT NULL",
		"eligible_basis_amount DECIMAL(12,4) NOT NULL",
		"released_basis_amount DECIMAL(12,4) NOT NULL DEFAULT 0.0000",
		"released_rebate_amount DECIMAL(12,4) NOT NULL DEFAULT 0.0000",
		"UNIQUE KEY uk_rebate_accruals_idempotency (idempotency_key)",
		"UNIQUE KEY uk_rebate_accruals_source_order (source_order_id)",
		"CONSTRAINT fk_rebate_accruals_order FOREIGN KEY (source_order_id) REFERENCES payment_orders(id) ON DELETE RESTRICT",
		"CONSTRAINT fk_rebate_accruals_rule FOREIGN KEY (rule_version) REFERENCES referral_rules(version) ON DELETE RESTRICT",
	}
	for _, value := range required {
		if !strings.Contains(sql, value) {
			t.Errorf("referral accrual migration missing %q", value)
		}
	}
	lower := strings.ToLower(sql)
	for _, forbidden := range []string{" float", " double"} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("referral accrual migration must not use floating-point money types: %q", forbidden)
		}
	}
}

func TestReferralDefaultRuleMigrationSetsTenPercent(t *testing.T) {
	content, err := os.ReadFile("../../migrations/0029_referral_default_rule_10pct.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(content)
	for _, value := range []string{"user_rebate_rate_bps = 1000", "agent_rebate_rate_bps = 1000", "'ref-20260901-001', 1000, 1000, 10000", "WHERE NOT EXISTS"} {
		if !strings.Contains(sql, value) {
			t.Errorf("default referral rule migration missing %q", value)
		}
	}
}

func TestDailyReferralWalletMigrationReplacesLegacyTablesAndAddsInvariants(t *testing.T) {
	content, err := os.ReadFile("../../migrations/0030_daily_referral_and_promo_wallet.sql")
	if err != nil { t.Fatal(err) }
	sql := string(content)
	for _, required := range []string{
		"ALTER TABLE wallets", "promo_balance DECIMAL(12,4)", "rebate_eligible_balance DECIMAL(12,4)",
		"chk_wallets_eligible_range", "ALTER TABLE transactions", "promo_credit", "promo_convert", "rebate_reverse",
		"funding_source ENUM('payment','redemption_code','admin_remediation','promo_conversion','admin_adjustment','refund','other')",
		"rebate_eligible_delta DECIMAL(12,4)", "rebate_basis_delta DECIMAL(12,4)", "rebate_business_date DATE",
		"CREATE TABLE referral_daily_settlements", "UNIQUE KEY uk_referral_daily_settlement_user_date",
		"related_daily_settlement_id CHAR(32)", "fk_agent_commission_entries_daily_settlement",
		"DROP TABLE promo_ledger_entries", "DROP TABLE rebate_release_events", "DROP TABLE promo_accounts", "DROP TABLE rebate_accruals",
	} {
		if !strings.Contains(sql, required) { t.Errorf("0030 missing %q", required) }
	}
	if strings.Contains(strings.ToLower(sql), "float") || strings.Contains(strings.ToLower(sql), "double") || strings.Contains(strings.ToLower(sql), "cutover_at") || strings.Contains(strings.ToLower(sql), "legacy_read_only") {
		t.Fatal("0030 must use integer-backed decimal accounting without compatibility cutover fields")
	}
}

func TestReferralReleaseMigrationDefinesLedgersAndAccountConstraints(t *testing.T) {
	content, err := os.ReadFile("../../migrations/0016_referral_release_ledgers.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(content)
	required := []string{
		"CREATE TABLE IF NOT EXISTS rebate_release_events",
		"source_request_id CHAR(32) NOT NULL",
		"source_newapi_log_id VARCHAR(64) NOT NULL",
		"transaction_no VARCHAR(128) NOT NULL",
		"destination ENUM('promo','commission') NOT NULL",
		"basis_amount DECIMAL(12,4) NOT NULL",
		"rebate_amount DECIMAL(12,4) NOT NULL",
		"UNIQUE KEY uk_rebate_release_events_transaction (transaction_no)",
		"UNIQUE KEY uk_rebate_release_events_source_accrual (source_newapi_log_id, accrual_id)",
		"CONSTRAINT fk_rebate_release_events_request FOREIGN KEY (source_request_id) REFERENCES request_logs(id) ON DELETE RESTRICT",
		"CREATE TABLE IF NOT EXISTS promo_accounts",
		"balance DECIMAL(12,4) NOT NULL DEFAULT 0.0000",
		"CONSTRAINT chk_promo_accounts_non_negative CHECK",
		"CREATE TABLE IF NOT EXISTS promo_ledger_entries",
		"UNIQUE KEY uk_promo_ledger_entries_transaction (transaction_no)",
		"CREATE TABLE IF NOT EXISTS agent_commission_accounts",
		"available_amount DECIMAL(12,4) NOT NULL DEFAULT 0.0000",
		"frozen_amount DECIMAL(12,4) NOT NULL DEFAULT 0.0000",
		"CONSTRAINT chk_agent_commission_accounts_non_negative CHECK",
		"CREATE TABLE IF NOT EXISTS agent_commission_entries",
		"type ENUM('release','freeze','unfreeze','payout','reverse') NOT NULL",
		"UNIQUE KEY uk_agent_commission_entries_transaction (transaction_no)",
	}
	for _, value := range required {
		if !strings.Contains(sql, value) {
			t.Errorf("referral release migration missing %q", value)
		}
	}
	lower := strings.ToLower(sql)
	for _, forbidden := range []string{" float", " double"} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("referral release migration must not use floating-point money types: %q", forbidden)
		}
	}
}

func TestAgentWithdrawalMigrationDefinesRequestsAndAuditAnchors(t *testing.T) {
	content, err := os.ReadFile("../../migrations/0017_agent_withdrawals.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(content)
	required := []string{
		"CREATE TABLE IF NOT EXISTS agent_withdrawal_requests",
		"amount DECIMAL(12,4) NOT NULL",
		"fee_amount DECIMAL(12,4) NOT NULL DEFAULT 0.0000",
		"net_amount DECIMAL(12,4) NOT NULL",
		"payout_method ENUM('alipay_manual','wechat_manual','bank_manual') NOT NULL",
		"payee_account_masked VARCHAR(128) NOT NULL",
		"payee_encrypted_ref VARCHAR(128) NOT NULL",
		"status ENUM('pending_review','approved','rejected','paid') NOT NULL DEFAULT 'pending_review'",
		"rule_version_snapshot VARCHAR(32) NOT NULL",
		"min_amount_snapshot DECIMAL(12,4) NOT NULL DEFAULT 0.0000",
		"payment_proof_summary VARCHAR(255) NULL",
		"KEY idx_agent_withdrawal_requests_user_created (user_id, created_at, id)",
		"KEY idx_agent_withdrawal_requests_status_created (status, created_at, id)",
		"CONSTRAINT fk_agent_withdrawal_requests_rule FOREIGN KEY (rule_version_snapshot) REFERENCES referral_rules(version) ON DELETE RESTRICT",
		"CONSTRAINT chk_agent_withdrawal_requests_amounts CHECK",
	}
	for _, value := range required {
		if !strings.Contains(sql, value) {
			t.Errorf("agent withdrawal migration missing %q", value)
		}
	}
	lower := strings.ToLower(sql)
	for _, forbidden := range []string{" float", " double", "auto_payout", "api_key", "secret"} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("agent withdrawal migration must not contain %q", forbidden)
		}
	}
}
