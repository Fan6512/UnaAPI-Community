package prelaunchreset

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"regexp"
	"sort"
	"strings"
	"time"
)

const EvidenceSchema = "unaapi.prelaunch-reset-evidence.v2"
const RehearsalEvidenceSchema = "unaapi.prelaunch-reset-evidence.v4"
const MaxEvidenceAge = 30 * time.Minute

var sha256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

type Metric struct {
	Name     string `json:"name"`
	RowCount int64  `json:"row_count"`
	Amount   string `json:"amount"`
	Unit     string `json:"unit"`
}

type Snapshot struct {
	Target       string   `json:"target"`
	DatabaseName string   `json:"database_name"`
	SourceSchema string   `json:"source_schema,omitempty"`
	Metrics      []Metric `json:"metrics"`
}

type EvidenceSources struct {
	UserClassification  string          `json:"user_classification"`
	PaymentGateway      string          `json:"payment_gateway"`
	Traffic             string          `json:"traffic"`
	ServiceControl      *EvidenceSource `json:"service_control,omitempty"`
	IngressControl      *EvidenceSource `json:"ingress_control,omitempty"`
	PaymentControl      *EvidenceSource `json:"payment_control,omitempty"`
	HistoricalBusiness  *EvidenceSource `json:"historical_business,omitempty"`
	DestructionApproval *EvidenceSource `json:"destruction_approval,omitempty"`
	DataDisposition     *EvidenceSource `json:"data_disposition,omitempty"`
}

type RebuildAuthorization struct {
	Purpose                         string `json:"purpose"`
	DestroyDatabase                 string `json:"destroy_database"`
	DevelopmentAcceptanceApproved   *bool  `json:"development_acceptance_approved"`
	DataDestructionApproved         *bool  `json:"data_destruction_approved"`
	FundsObligationsCleared         *bool  `json:"funds_obligations_cleared"`
	RequiredRetentionPlanApproved   *bool  `json:"required_retention_plan_approved"`
	CrossServiceDispositionComplete *bool  `json:"cross_service_disposition_complete"`
}

type EvidenceSource struct {
	SourceRef            string    `json:"source_ref"`
	SHA256               string    `json:"sha256"`
	AttestedBy           string    `json:"attested_by"`
	ObservedAt           time.Time `json:"observed_at"`
	ExpiresAt            time.Time `json:"expires_at"`
	Target               string    `json:"target"`
	DatabaseName         string    `json:"database_name"`
	CandidateSHA         string    `json:"candidate_sha"`
	AuthoritativeMainSHA string    `json:"authoritative_main_sha"`
	EnvironmentIdentity  string    `json:"environment_identity"`
	SnapshotSHA256       string    `json:"snapshot_sha256"`
}

type QuiescenceComponent struct {
	ID             string `json:"id"`
	ActiveReplicas *int64 `json:"active_replicas"`
	SourceRef      string `json:"source_ref"`
	SHA256         string `json:"sha256"`
}

type Quiescence struct {
	ObservedAt              time.Time             `json:"observed_at"`
	ExpiresAt               time.Time             `json:"expires_at"`
	Target                  string                `json:"target"`
	DatabaseName            string                `json:"database_name"`
	CandidateSHA            string                `json:"candidate_sha"`
	AuthoritativeMainSHA    string                `json:"authoritative_main_sha"`
	EnvironmentIdentity     string                `json:"environment_identity"`
	SnapshotSHA256          string                `json:"snapshot_sha256"`
	DeploymentLockActive    *bool                 `json:"deployment_lock_active"`
	TargetDBSessionsDrained *bool                 `json:"target_db_sessions_drained"`
	Components              []QuiescenceComponent `json:"components"`
}

type Evidence struct {
	Schema                    string                `json:"schema"`
	Target                    string                `json:"target"`
	DatabaseName              string                `json:"database_name"`
	CandidateSHA              string                `json:"candidate_sha"`
	AuthoritativeMainSHA      string                `json:"authoritative_main_sha,omitempty"`
	EnvironmentIdentity       string                `json:"environment_identity"`
	SnapshotSHA256            string                `json:"snapshot_sha256"`
	ObservedAt                time.Time             `json:"observed_at"`
	ExpiresAt                 time.Time             `json:"expires_at"`
	AttestedBy                string                `json:"attested_by"`
	RealUsersEverExisted      *bool                 `json:"real_users_ever_existed"`
	RealPaymentsEverReceived  *bool                 `json:"real_payments_ever_received"`
	RealRechargesEverCredited *bool                 `json:"real_recharges_ever_credited"`
	RealFundsEverHeld         *bool                 `json:"real_funds_ever_held"`
	PublicTrafficEverServed   *bool                 `json:"public_traffic_ever_served"`
	PublicIngressEnabled      *bool                 `json:"public_ingress_enabled"`
	PaymentCapabilityEnabled  *bool                 `json:"payment_capability_enabled"`
	Sources                   EvidenceSources       `json:"sources"`
	Quiescence                *Quiescence           `json:"quiescence,omitempty"`
	Authorization             *RebuildAuthorization `json:"authorization,omitempty"`
}

type Report struct {
	Decision       string    `json:"decision"`
	Reasons        []string  `json:"reasons"`
	Target         string    `json:"target"`
	DatabaseName   string    `json:"database_name"`
	SnapshotSHA256 string    `json:"snapshot_sha256"`
	CheckedAt      time.Time `json:"checked_at"`
}

var requiredMetrics = []string{
	"users", "api_keys", "wallets", "wallet_balance", "wallet_frozen", "wallet_promo", "wallet_recharge_frozen", "wallet_promo_frozen",
	"transactions", "recharge_codes", "payment_orders", "payment_order_funds", "payment_fund_allocations", "payment_outflows", "request_logs",
	"referral_profiles", "referral_links", "referral_daily_settlements", "referral_risk_events", "referral_reversal_records", "referral_recovery_records",
	"commission_accounts", "commission_entries", "withdrawals", "three_fund_commission_migrations",
	"outbox_events", "billing_ingest_state", "billing_ingest_hold", "risk_events", "audit_logs",
	"signal.gateway_identifiers", "signal.payment_artifacts", "signal.withdrawal_paid",
	"signal.outbox_unfinished",
}

var requiredConfigurationMetrics = map[string]int64{"config.referral_rules": 1, "config.risk_rules": 15}

// Evaluate 只判断是否可进入人工清库复核；通过结果本身不执行或授权删除。
func Evaluate(snapshot Snapshot, evidence Evidence, now time.Time, maxAge time.Duration) Report {
	if maxAge <= 0 || maxAge > MaxEvidenceAge {
		maxAge = MaxEvidenceAge
	}
	hash := SnapshotHash(snapshot)
	report := Report{Decision: "refused", Target: snapshot.Target, DatabaseName: snapshot.DatabaseName, SnapshotSHA256: hash, CheckedAt: now.UTC()}
	reasons := make([]string, 0)
	metrics := make(map[string]Metric, len(snapshot.Metrics))
	for _, metric := range snapshot.Metrics {
		if metric.Name == "" || metric.RowCount < 0 || metric.Amount == "" || metric.Unit == "" {
			reasons = append(reasons, "数据库快照包含无效指标")
			continue
		}
		if _, exists := metrics[metric.Name]; exists {
			reasons = append(reasons, "数据库快照包含重复指标: "+metric.Name)
			continue
		}
		metrics[metric.Name] = metric
	}
	for _, name := range requiredMetrics {
		if _, exists := metrics[name]; !exists {
			reasons = append(reasons, "数据库快照缺少必需指标: "+name)
		}
	}
	if snapshot.Target == "prelaunch-rehearsal" {
		if snapshot.SourceSchema != "current-0032" && snapshot.SourceSchema != "legacy-0023" {
			reasons = append(reasons, "当前数据库迁移版本不受支持")
		}
		for _, name := range []string{"cross.newapi_tokens", "cross.newapi_token_provisions", "cross.newapi_nonservice_users", "cross.newapi_quota_data", "cross.newapi_usage_logs", "cross.newapi_used_quota"} {
			metric, exists := metrics[name]
			if !exists || (name == "cross.newapi_used_quota" && metric.RowCount != 1) || (name != "cross.newapi_used_quota" && metric.RowCount != 0) || !zeroAmount(metric.Amount) {
				reasons = append(reasons, "跨服务旧身份或 Token 未处置: "+name)
			}
		}
		for _, name := range []string{"cross.newapi_service_users", "cross.newapi_service_quota"} {
			metric, exists := metrics[name]
			if !exists || metric.RowCount != 1 || metric.Amount == "" {
				reasons = append(reasons, "NewAPI 服务账号保护额度快照缺失: "+name)
			}
		}
		for _, name := range []string{"wallet_balance", "wallet_frozen", "wallet_promo", "wallet_recharge_frozen", "wallet_promo_frozen"} {
			if metric, exists := metrics[name]; exists && !zeroAmount(metric.Amount) {
				reasons = append(reasons, "存在未处置钱包余额: "+name)
			}
		}
		for _, name := range []string{"transactions", "recharge_codes", "payment_orders", "payment_order_funds", "payment_fund_allocations", "payment_outflows", "referral_daily_settlements", "referral_reversal_records", "referral_recovery_records", "commission_accounts", "commission_entries", "withdrawals", "three_fund_commission_migrations", "billing_ingest_hold", "signal.gateway_identifiers", "signal.payment_artifacts", "signal.withdrawal_paid", "signal.outbox_unfinished"} {
			if metric, exists := metrics[name]; exists && (metric.RowCount != 0 || !zeroAmount(metric.Amount)) {
				reasons = append(reasons, "存在未处置资金或跨服务状态: "+name)
			}
		}
		if snapshot.SourceSchema == "legacy-0023" {
			for _, name := range []string{"legacy.promo_accounts", "legacy.promo_ledger_entries", "legacy.rebate_accruals", "legacy.rebate_release_events"} {
				metric, exists := metrics[name]
				if !exists || metric.RowCount != 0 || !zeroAmount(metric.Amount) {
					reasons = append(reasons, "旧资金账本未处置或快照缺失: "+name)
				}
			}
		}
	} else {
		for _, name := range requiredMetrics {
			if metric, exists := metrics[name]; exists && (metric.RowCount != 0 || !zeroAmount(metric.Amount)) {
				reasons = append(reasons, "数据库不是空的上线前测试库: "+name)
			}
		}
	}

	wantSchema := EvidenceSchema
	if snapshot.Target == "prelaunch-rehearsal" {
		wantSchema = RehearsalEvidenceSchema
	}
	if evidence.Schema != wantSchema {
		reasons = append(reasons, "运营证据 schema 缺失或不受支持")
	}
	if strings.TrimSpace(snapshot.Target) == "" || evidence.Target != snapshot.Target {
		reasons = append(reasons, "运营证据与目标环境不匹配")
	}
	if strings.TrimSpace(snapshot.DatabaseName) == "" || evidence.DatabaseName != snapshot.DatabaseName {
		reasons = append(reasons, "运营证据与数据库名称不匹配")
	}
	for name, expected := range requiredConfigurationMetrics {
		metric, exists := metrics[name]
		if !exists {
			reasons = append(reasons, "数据库快照缺少必需配置指标: "+name)
		} else if metric.RowCount != expected || !zeroAmount(metric.Amount) {
			reasons = append(reasons, "数据库迁移种子配置不符合预期: "+name)
		}
	}
	if strings.TrimSpace(evidence.CandidateSHA) == "" {
		reasons = append(reasons, "运营证据缺少候选提交 SHA")
	}
	if strings.TrimSpace(evidence.EnvironmentIdentity) == "" {
		reasons = append(reasons, "运营证据缺少环境标识")
	}
	if evidence.SnapshotSHA256 != hash {
		reasons = append(reasons, "运营证据未绑定当前数据库快照")
	}
	if strings.TrimSpace(evidence.AttestedBy) == "" {
		reasons = append(reasons, "运营证据缺少确认人")
	}
	if evidence.ObservedAt.IsZero() || evidence.ObservedAt.After(now.Add(5*time.Minute)) || now.Sub(evidence.ObservedAt) > maxAge {
		reasons = append(reasons, "运营证据缺失、来自未来或已经过期")
	}
	if evidence.ExpiresAt.IsZero() || !evidence.ExpiresAt.After(now) || !evidence.ExpiresAt.After(evidence.ObservedAt) || evidence.ExpiresAt.Sub(evidence.ObservedAt) > maxAge {
		reasons = append(reasons, "运营证据有效期无效或过长")
	}
	if strings.TrimSpace(evidence.Sources.UserClassification) == "" || strings.TrimSpace(evidence.Sources.PaymentGateway) == "" || strings.TrimSpace(evidence.Sources.Traffic) == "" {
		reasons = append(reasons, "运营证据缺少用户、支付或流量来源说明")
	}
	if snapshot.Target == "prelaunch-rehearsal" {
		validateRehearsalEvidence(&reasons, snapshot, evidence, hash, now, maxAge)
	}
	if snapshot.Target == "prelaunch-rehearsal" {
		if evidence.RealUsersEverExisted == nil || evidence.PublicTrafficEverServed == nil {
			reasons = append(reasons, "真实用户或公开流量历史未明确记录")
		}
	} else {
		requireExplicitFalse(&reasons, evidence.RealUsersEverExisted, "真实用户条件未明确核验", "已经出现真实用户")
		requireExplicitFalse(&reasons, evidence.PublicTrafficEverServed, "历史公开流量条件未明确核验", "已经承载公开流量")
	}
	requireExplicitFalse(&reasons, evidence.RealPaymentsEverReceived, "真实支付条件未明确核验", "已经收到真实支付")
	requireExplicitFalse(&reasons, evidence.RealRechargesEverCredited, "真实充值条件未明确核验", "已经发生真实充值入账")
	requireExplicitFalse(&reasons, evidence.RealFundsEverHeld, "真实资金条件未明确核验", "已经持有真实资金")
	requireExplicitFalse(&reasons, evidence.PublicIngressEnabled, "当前公开入口条件未明确核验", "公开流量入口当前已启用")
	requireExplicitFalse(&reasons, evidence.PaymentCapabilityEnabled, "当前支付能力条件未明确核验", "真实支付能力当前已启用")

	report.Reasons = uniqueSorted(reasons)
	if len(report.Reasons) == 0 {
		report.Decision = "eligible_for_manual_reset_review"
	}
	return report
}

var requiredQuiescenceComponents = []string{
	"business-api", "referral-settlement", "outbox", "billing", "payment-recharge",
	"outflow-withdrawal", "deployment-migration", "public-ingress", "payment-capability",
}

func validateRehearsalEvidence(reasons *[]string, snapshot Snapshot, evidence Evidence, hash string, now time.Time, maxAge time.Duration) {
	authorization := evidence.Authorization
	if authorization == nil {
		*reasons = append(*reasons, "缺少本次数据销毁授权与处置合同")
	} else {
		if authorization.Purpose != "development-acceptance" || authorization.DestroyDatabase != snapshot.DatabaseName {
			*reasons = append(*reasons, "开发验收用途或精确销毁范围不匹配")
		}
		requireExplicitTrue(reasons, authorization.DevelopmentAcceptanceApproved, "开发验收用途未批准", "开发验收用途未批准")
		requireExplicitTrue(reasons, authorization.DataDestructionApproved, "数据销毁未授权", "数据销毁未授权")
		requireExplicitTrue(reasons, authorization.FundsObligationsCleared, "资金义务未核清", "资金义务未核清")
		requireExplicitTrue(reasons, authorization.RequiredRetentionPlanApproved, "保留方案未批准", "保留方案未批准")
		requireExplicitTrue(reasons, authorization.CrossServiceDispositionComplete, "跨服务处置未完成", "跨服务处置未完成")
	}
	if !fullSHA(evidence.AuthoritativeMainSHA) {
		*reasons = append(*reasons, "运营证据缺少有效 authoritative main SHA")
	}
	for name, source := range map[string]*EvidenceSource{
		"service_control":      evidence.Sources.ServiceControl,
		"ingress_control":      evidence.Sources.IngressControl,
		"payment_control":      evidence.Sources.PaymentControl,
		"historical_business":  evidence.Sources.HistoricalBusiness,
		"destruction_approval": evidence.Sources.DestructionApproval,
		"data_disposition":     evidence.Sources.DataDisposition,
	} {
		if source == nil {
			*reasons = append(*reasons, "运营证据缺少结构化来源: "+name)
			continue
		}
		if strings.TrimSpace(source.SourceRef) == "" || !sha256Pattern.MatchString(source.SHA256) || strings.TrimSpace(source.AttestedBy) == "" {
			*reasons = append(*reasons, "运营证据来源无效: "+name)
		}
		if !freshWindow(source.ObservedAt, source.ExpiresAt, now, maxAge) {
			*reasons = append(*reasons, "运营证据来源过期: "+name)
		}
		if source.Target != snapshot.Target || source.DatabaseName != snapshot.DatabaseName || source.CandidateSHA != evidence.CandidateSHA || source.AuthoritativeMainSHA != evidence.AuthoritativeMainSHA || source.EnvironmentIdentity != evidence.EnvironmentIdentity || source.SnapshotSHA256 != hash {
			*reasons = append(*reasons, "运营证据来源绑定不匹配: "+name)
		}
	}
	q := evidence.Quiescence
	if q == nil {
		*reasons = append(*reasons, "缺少服务静默证据")
		return
	}
	if !freshWindow(q.ObservedAt, q.ExpiresAt, now, maxAge) {
		*reasons = append(*reasons, "服务静默证据缺失、来自未来或过期")
	}
	if q.Target != snapshot.Target || q.DatabaseName != snapshot.DatabaseName || q.CandidateSHA != evidence.CandidateSHA || q.AuthoritativeMainSHA != evidence.AuthoritativeMainSHA || q.EnvironmentIdentity != evidence.EnvironmentIdentity || q.SnapshotSHA256 != hash {
		*reasons = append(*reasons, "服务静默证据绑定不匹配")
	}
	requireExplicitTrue(reasons, q.DeploymentLockActive, "部署/迁移锁条件未明确核验", "部署/迁移锁未保持")
	requireExplicitTrue(reasons, q.TargetDBSessionsDrained, "目标数据库会话排空条件未明确核验", "目标数据库会话未排空")
	components := make(map[string]struct{}, len(q.Components))
	for _, component := range q.Components {
		if _, exists := components[component.ID]; exists {
			*reasons = append(*reasons, "服务静默证据包含重复 component: "+component.ID)
			continue
		}
		components[component.ID] = struct{}{}
		if component.ActiveReplicas == nil || *component.ActiveReplicas != 0 || strings.TrimSpace(component.SourceRef) == "" || !sha256Pattern.MatchString(component.SHA256) {
			*reasons = append(*reasons, "服务仍活动或 component 证据无效: "+component.ID)
		}
	}
	for _, id := range requiredQuiescenceComponents {
		if _, exists := components[id]; !exists {
			*reasons = append(*reasons, "服务静默证据缺少 component: "+id)
		}
	}
	for id := range components {
		if !contains(requiredQuiescenceComponents, id) {
			*reasons = append(*reasons, "服务静默证据包含未知 component: "+id)
		}
	}
}

func freshWindow(observed, expires, now time.Time, maxAge time.Duration) bool {
	return !observed.IsZero() && !observed.After(now) && now.Sub(observed) <= maxAge && !expires.IsZero() && expires.After(now) && expires.After(observed) && expires.Sub(observed) <= maxAge
}

func fullSHA(value string) bool {
	if len(value) != 40 {
		return false
	}
	for _, ch := range value {
		if (ch < '0' || ch > '9') && (ch < 'a' || ch > 'f') {
			return false
		}
	}
	return true
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func zeroAmount(value string) bool {
	parsed, ok := new(big.Rat).SetString(strings.TrimSpace(value))
	return ok && parsed.Sign() == 0
}

func requireExplicitFalse(reasons *[]string, value *bool, missing, unsafe string) {
	if value == nil {
		*reasons = append(*reasons, missing)
	} else if *value {
		*reasons = append(*reasons, unsafe)
	}
}

func requireExplicitTrue(reasons *[]string, value *bool, missing, unsafe string) {
	if value == nil {
		*reasons = append(*reasons, missing)
	} else if !*value {
		*reasons = append(*reasons, unsafe)
	}
}

func SnapshotHash(snapshot Snapshot) string {
	copySnapshot := snapshot
	copySnapshot.Metrics = append([]Metric(nil), snapshot.Metrics...)
	sort.Slice(copySnapshot.Metrics, func(i, j int) bool { return copySnapshot.Metrics[i].Name < copySnapshot.Metrics[j].Name })
	raw, _ := json.Marshal(copySnapshot)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func ValidateReadOnlySQL(raw string) error {
	lines := strings.Split(raw, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if trimmed := strings.TrimSpace(line); trimmed != "" && !strings.HasPrefix(trimmed, "--") {
			kept = append(kept, trimmed)
		}
	}
	statement := strings.TrimSpace(strings.Join(kept, " "))
	if !strings.HasPrefix(strings.ToUpper(statement), "SELECT ") {
		return fmt.Errorf("guard SQL must start with SELECT")
	}
	if strings.Count(statement, ";") > 1 || (strings.Contains(statement, ";") && !strings.HasSuffix(statement, ";")) {
		return fmt.Errorf("guard SQL must contain one statement")
	}
	upper := strings.ToUpper(statement)
	for _, forbidden := range []string{" INSERT ", " UPDATE ", " DELETE ", " DROP ", " ALTER ", " TRUNCATE ", " CREATE ", " REPLACE ", " GRANT ", " REVOKE ", " CALL ", " OUTFILE ", " DUMPFILE ", " LOCK "} {
		if strings.Contains(" "+upper+" ", forbidden) {
			return fmt.Errorf("guard SQL contains forbidden token %s", strings.TrimSpace(forbidden))
		}
	}
	return nil
}

func uniqueSorted(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		seen[value] = struct{}{}
	}
	result := make([]string, 0, len(seen))
	for value := range seen {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}
