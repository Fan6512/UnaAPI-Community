package prelaunchreset

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEvaluateRefusesUnsafeOrStaleEvidence(t *testing.T) {
	now := time.Date(2026, 9, 9, 12, 0, 0, 0, time.UTC)
	snapshot := safeSnapshot()
	evidence := safeEvidence(snapshot, now)
	tests := []struct {
		name   string
		mutate func(*Snapshot, *Evidence)
		want   string
	}{
		{"missing evidence", func(_ *Snapshot, value *Evidence) { *value = Evidence{} }, "schema"},
		{"omitted condition", func(_ *Snapshot, value *Evidence) { value.RealUsersEverExisted = nil }, "未明确核验"},
		{"real user", func(_ *Snapshot, value *Evidence) { value.RealUsersEverExisted = boolPtr(true) }, "真实用户"},
		{"real payment", func(_ *Snapshot, value *Evidence) { value.RealPaymentsEverReceived = boolPtr(true) }, "真实支付"},
		{"real recharge", func(_ *Snapshot, value *Evidence) { value.RealRechargesEverCredited = boolPtr(true) }, "真实充值"},
		{"real funds", func(_ *Snapshot, value *Evidence) { value.RealFundsEverHeld = boolPtr(true) }, "真实资金"},
		{"historical public traffic", func(_ *Snapshot, value *Evidence) { value.PublicTrafficEverServed = boolPtr(true) }, "公开流量"},
		{"public ingress enabled", func(_ *Snapshot, value *Evidence) { value.PublicIngressEnabled = boolPtr(true) }, "入口当前已启用"},
		{"payment enabled", func(_ *Snapshot, value *Evidence) { value.PaymentCapabilityEnabled = boolPtr(true) }, "支付能力当前已启用"},
		{"gateway identifier", func(value *Snapshot, evidence *Evidence) {
			metricByName(t, value, "signal.gateway_identifiers").RowCount = 1
			evidence.SnapshotSHA256 = SnapshotHash(*value)
		}, "gateway_identifiers"},
		{"missing aggregate metric", func(value *Snapshot, evidence *Evidence) {
			value.Metrics = value.Metrics[1:]
			evidence.SnapshotSHA256 = SnapshotHash(*value)
		}, "缺少必需指标"},
		{"stale evidence", func(_ *Snapshot, value *Evidence) {
			value.ObservedAt = now.Add(-31 * time.Minute)
			value.ExpiresAt = now.Add(time.Minute)
		}, "过期"},
		{"changed snapshot", func(value *Snapshot, _ *Evidence) { value.Metrics[0].RowCount++ }, "当前数据库快照"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			currentSnapshot := snapshot
			currentSnapshot.Metrics = append([]Metric(nil), snapshot.Metrics...)
			currentEvidence := evidence
			tt.mutate(&currentSnapshot, &currentEvidence)
			report := Evaluate(currentSnapshot, currentEvidence, now, 30*time.Minute)
			if report.Decision != "refused" || !strings.Contains(strings.Join(report.Reasons, "|"), tt.want) {
				t.Fatalf("report=%+v, want refused containing %q", report, tt.want)
			}
		})
	}
}

func TestEvaluateAllowsOnlyCurrentDisposableSnapshot(t *testing.T) {
	now := time.Date(2026, 9, 9, 12, 0, 0, 0, time.UTC)
	snapshot := safeSnapshot()
	report := Evaluate(snapshot, safeEvidence(snapshot, now), now, 30*time.Minute)
	if report.Decision != "eligible_for_manual_reset_review" || len(report.Reasons) != 0 {
		t.Fatalf("report=%+v", report)
	}
}

func TestEvaluateRehearsalEvidenceAndQuiescenceFailClosed(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	for name, mutate := range map[string]func(*Evidence){
		"missing quiescence":           func(e *Evidence) { e.Quiescence = nil },
		"stale quiescence":             func(e *Evidence) { e.Quiescence.ObservedAt = now.Add(-time.Hour) },
		"wrong quiescence target":      func(e *Evidence) { e.Quiescence.Target = "wrong" },
		"wrong quiescence base":        func(e *Evidence) { e.Quiescence.AuthoritativeMainSHA = strings.Repeat("b", 40) },
		"wrong quiescence candidate":   func(e *Evidence) { e.Quiescence.CandidateSHA = strings.Repeat("b", 40) },
		"wrong quiescence UUID":        func(e *Evidence) { e.Quiescence.EnvironmentIdentity = "wrong" },
		"wrong quiescence snapshot":    func(e *Evidence) { e.Quiescence.SnapshotSHA256 = strings.Repeat("0", 64) },
		"deployment active":            func(e *Evidence) { e.Quiescence.DeploymentLockActive = boolPtr(false) },
		"sessions active":              func(e *Evidence) { e.Quiescence.TargetDBSessionsDrained = boolPtr(false) },
		"business api active":          func(e *Evidence) { *e.Quiescence.Components[0].ActiveReplicas = 1 },
		"settlement active":            func(e *Evidence) { *e.Quiescence.Components[1].ActiveReplicas = 1 },
		"outbox active":                func(e *Evidence) { *e.Quiescence.Components[2].ActiveReplicas = 1 },
		"billing active":               func(e *Evidence) { *e.Quiescence.Components[3].ActiveReplicas = 1 },
		"payment active":               func(e *Evidence) { *e.Quiescence.Components[4].ActiveReplicas = 1 },
		"outflow active":               func(e *Evidence) { *e.Quiescence.Components[5].ActiveReplicas = 1 },
		"migration active":             func(e *Evidence) { *e.Quiescence.Components[6].ActiveReplicas = 1 },
		"ingress active":               func(e *Evidence) { *e.Quiescence.Components[7].ActiveReplicas = 1 },
		"payment capability active":    func(e *Evidence) { *e.Quiescence.Components[8].ActiveReplicas = 1 },
		"missing component":            func(e *Evidence) { e.Quiescence.Components = e.Quiescence.Components[1:] },
		"unknown component":            func(e *Evidence) { e.Quiescence.Components[0].ID = "unknown" },
		"missing service source":       func(e *Evidence) { e.Sources.ServiceControl = nil },
		"stale source":                 func(e *Evidence) { e.Sources.IngressControl.ObservedAt = now.Add(-time.Hour) },
		"source binding mismatch":      func(e *Evidence) { e.Sources.PaymentControl.CandidateSHA = strings.Repeat("b", 40) },
		"source malformed hash":        func(e *Evidence) { e.Sources.HistoricalBusiness.SHA256 = "bad" },
		"missing destruction approval": func(e *Evidence) { e.Sources.DestructionApproval = nil },
		"wrong destruction scope":      func(e *Evidence) { e.Authorization.DestroyDatabase = "other" },
		"destruction not approved":     func(e *Evidence) { e.Authorization.DataDestructionApproved = boolPtr(false) },
		"funds not cleared":            func(e *Evidence) { e.Authorization.FundsObligationsCleared = boolPtr(false) },
		"retention not approved":       func(e *Evidence) { e.Authorization.RequiredRetentionPlanApproved = boolPtr(false) },
		"cross service pending":        func(e *Evidence) { e.Authorization.CrossServiceDispositionComplete = boolPtr(false) },
	} {
		t.Run(name, func(t *testing.T) {
			snapshot := safeSnapshot()
			snapshot.Target = "prelaunch-rehearsal"
			evidence := safeRehearsalEvidence(snapshot, now)
			mutate(&evidence)
			report := Evaluate(snapshot, evidence, now, MaxEvidenceAge)
			if report.Decision != "refused" {
				t.Fatalf("unsafe rehearsal evidence accepted: %+v", report)
			}
		})
	}
	snapshot := safeSnapshot()
	snapshot.Target = "prelaunch-rehearsal"
	if report := Evaluate(snapshot, safeRehearsalEvidence(snapshot, now), now, MaxEvidenceAge); report.Decision != "eligible_for_manual_reset_review" {
		t.Fatalf("valid rehearsal evidence refused: %+v", report)
	}
}

func TestAuthorizedRebuildPreservesRealUserHistoryAndRefusesObligations(t *testing.T) {
	now := time.Date(2026, 9, 27, 12, 0, 0, 0, time.UTC)
	snapshot := safeSnapshot()
	snapshot.Target = "prelaunch-rehearsal"
	metricByName(t, &snapshot, "users").RowCount = 6
	metricByName(t, &snapshot, "wallets").RowCount = 5
	metricByName(t, &snapshot, "api_keys").RowCount = 3
	metricByName(t, &snapshot, "outbox_events").RowCount = 11
	evidence := safeRehearsalEvidence(snapshot, now)
	evidence.RealUsersEverExisted = boolPtr(true)
	evidence.PublicTrafficEverServed = boolPtr(true)
	if report := Evaluate(snapshot, evidence, now, MaxEvidenceAge); report.Decision != "eligible_for_manual_reset_review" {
		t.Fatalf("authorized real history refused: %+v", report)
	}
	for _, name := range []string{"wallet_balance", "transactions", "payment_orders", "signal.outbox_unfinished", "cross.newapi_tokens", "cross.newapi_token_provisions", "cross.newapi_nonservice_users", "cross.newapi_quota_data", "cross.newapi_usage_logs", "cross.newapi_used_quota"} {
		t.Run(name, func(t *testing.T) {
			changed := snapshot
			changed.Metrics = append([]Metric(nil), snapshot.Metrics...)
			metric := metricByName(t, &changed, name)
			if name == "wallet_balance" || name == "cross.newapi_used_quota" {
				metric.Amount = "1.00"
			} else {
				metric.RowCount = 1
			}
			current := safeRehearsalEvidence(changed, now)
			current.RealUsersEverExisted = boolPtr(true)
			current.PublicTrafficEverServed = boolPtr(true)
			if report := Evaluate(changed, current, now, MaxEvidenceAge); report.Decision != "refused" {
				t.Fatalf("unsettled obligation accepted: %+v", report)
			}
		})
	}
}

func TestGuardDecisionTransitionsFromRefusedToEligible(t *testing.T) {
	now := time.Date(2026, 9, 9, 12, 0, 0, 0, time.UTC)
	snapshot := safeSnapshot()
	red := Evaluate(snapshot, Evidence{}, now, 30*time.Minute)
	if red.Decision != "refused" {
		t.Fatalf("red decision=%s", red.Decision)
	}
	t.Logf("RED: decision=%s reasons=%d", red.Decision, len(red.Reasons))
	green := Evaluate(snapshot, safeEvidence(snapshot, now), now, 30*time.Minute)
	if green.Decision != "eligible_for_manual_reset_review" {
		t.Fatalf("green report=%+v", green)
	}
	t.Logf("GREEN: decision=%s reasons=%d", green.Decision, len(green.Reasons))
}

func TestVerificationSQLIsSingleReadOnlyStatement(t *testing.T) {
	path := filepath.Join("..", "..", "migrations", "verification", "0030_prelaunch_empty_reset_guard.sql")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateReadOnlySQL(string(raw)); err != nil {
		t.Fatal(err)
	}
	for _, name := range requiredMetrics {
		if !strings.Contains(string(raw), "'"+name+"'") {
			t.Errorf("verification SQL is missing required metric %q", name)
		}
	}
}

func TestValidateReadOnlySQLRejectsMutationsAndMultipleStatements(t *testing.T) {
	for _, raw := range []string{
		"DELETE FROM users;",
		"SELECT COUNT(*) FROM users; DROP TABLE users;",
		"SELECT COUNT(*) INTO OUTFILE '/tmp/count' FROM users;",
	} {
		if err := ValidateReadOnlySQL(raw); err == nil {
			t.Fatalf("accepted unsafe SQL %q", raw)
		}
	}
}

func TestSnapshotHashIsStableAcrossMetricOrder(t *testing.T) {
	left := safeSnapshot()
	right := left
	right.Metrics = append([]Metric(nil), left.Metrics...)
	for i, j := 0, len(right.Metrics)-1; i < j; i, j = i+1, j-1 {
		right.Metrics[i], right.Metrics[j] = right.Metrics[j], right.Metrics[i]
	}
	if SnapshotHash(left) != SnapshotHash(right) {
		t.Fatal("snapshot hash must not depend on SQL row order")
	}
}

func TestZeroAmountRejectsMalformedValues(t *testing.T) {
	for _, value := range []string{"", "0-0", "0+0", "zero", "1", "0.01"} {
		if zeroAmount(value) {
			t.Fatalf("accepted nonzero or malformed amount %q", value)
		}
	}
	for _, value := range []string{"0", "0.0000", "+0", "-0.0"} {
		if !zeroAmount(value) {
			t.Fatalf("rejected exact numeric zero %q", value)
		}
	}
}

func safeSnapshot() Snapshot {
	metrics := make([]Metric, 0, len(requiredMetrics)+len(requiredConfigurationMetrics))
	for _, name := range requiredMetrics {
		metrics = append(metrics, Metric{Name: name, Amount: "0", Unit: "rows"})
	}
	for name, count := range requiredConfigurationMetrics {
		metrics = append(metrics, Metric{Name: name, RowCount: count, Amount: "0", Unit: "rows"})
	}
	for _, name := range []string{"cross.newapi_tokens", "cross.newapi_token_provisions", "cross.newapi_nonservice_users", "cross.newapi_quota_data", "cross.newapi_usage_logs"} {
		metrics = append(metrics, Metric{Name: name, Amount: "0", Unit: "rows"})
	}
	metrics = append(metrics, Metric{Name: "cross.newapi_service_users", RowCount: 1, Amount: "0", Unit: "rows"}, Metric{Name: "cross.newapi_service_quota", RowCount: 1, Amount: "100000000", Unit: "quota"}, Metric{Name: "cross.newapi_used_quota", RowCount: 1, Amount: "0", Unit: "quota"})
	snapshot := Snapshot{Target: "prelaunch", DatabaseName: "unaapi", SourceSchema: "current-0032", Metrics: metrics}
	return snapshot
}

func metricByName(t *testing.T, snapshot *Snapshot, name string) *Metric {
	if t != nil {
		t.Helper()
	}
	for index := range snapshot.Metrics {
		if snapshot.Metrics[index].Name == name {
			return &snapshot.Metrics[index]
		}
	}
	if t != nil {
		t.Fatalf("metric %q not found", name)
	}
	panic("metric not found: " + name)
}

func safeEvidence(snapshot Snapshot, now time.Time) Evidence {
	return Evidence{
		Schema: EvidenceSchema, Target: snapshot.Target, DatabaseName: snapshot.DatabaseName,
		CandidateSHA: strings.Repeat("a", 40), EnvironmentIdentity: "disposable-local-mysql",
		SnapshotSHA256: SnapshotHash(snapshot), ObservedAt: now.Add(-time.Minute), ExpiresAt: now.Add(10 * time.Minute), AttestedBy: "product-owner",
		Sources:              EvidenceSources{UserClassification: "test-account inventory", PaymentGateway: "merchant-console export", Traffic: "edge access-log review"},
		RealUsersEverExisted: boolPtr(false), RealPaymentsEverReceived: boolPtr(false), RealRechargesEverCredited: boolPtr(false),
		RealFundsEverHeld:       boolPtr(false),
		PublicTrafficEverServed: boolPtr(false), PublicIngressEnabled: boolPtr(false), PaymentCapabilityEnabled: boolPtr(false),
	}
}

func safeRehearsalEvidence(snapshot Snapshot, now time.Time) Evidence {
	evidence := safeEvidence(snapshot, now)
	evidence.Schema = RehearsalEvidenceSchema
	evidence.AuthoritativeMainSHA = strings.Repeat("a", 40)
	hash := SnapshotHash(snapshot)
	source := func(ref string) *EvidenceSource {
		return &EvidenceSource{SourceRef: ref, SHA256: strings.Repeat("a", 64), AttestedBy: "independent-operator", ObservedAt: now.Add(-time.Minute), ExpiresAt: now.Add(10 * time.Minute), Target: snapshot.Target, DatabaseName: snapshot.DatabaseName, CandidateSHA: evidence.CandidateSHA, AuthoritativeMainSHA: evidence.AuthoritativeMainSHA, EnvironmentIdentity: evidence.EnvironmentIdentity, SnapshotSHA256: hash}
	}
	evidence.Sources.ServiceControl = source("service-control/fixture")
	evidence.Sources.IngressControl = source("ingress-control/fixture")
	evidence.Sources.PaymentControl = source("payment-control/fixture")
	evidence.Sources.HistoricalBusiness = source("historical-business/fixture")
	evidence.Sources.DestructionApproval = source("destruction-approval/fixture")
	evidence.Sources.DataDisposition = source("data-disposition/fixture")
	evidence.Authorization = &RebuildAuthorization{Purpose: "development-acceptance", DestroyDatabase: snapshot.DatabaseName, DevelopmentAcceptanceApproved: boolPtr(true), DataDestructionApproved: boolPtr(true), FundsObligationsCleared: boolPtr(true), RequiredRetentionPlanApproved: boolPtr(true), CrossServiceDispositionComplete: boolPtr(true)}
	components := make([]QuiescenceComponent, 0, len(requiredQuiescenceComponents))
	for _, id := range requiredQuiescenceComponents {
		zero := int64(0)
		components = append(components, QuiescenceComponent{ID: id, ActiveReplicas: &zero, SourceRef: "component/" + id, SHA256: strings.Repeat("b", 64)})
	}
	evidence.Quiescence = &Quiescence{ObservedAt: now.Add(-time.Minute), ExpiresAt: now.Add(10 * time.Minute), Target: snapshot.Target, DatabaseName: snapshot.DatabaseName, CandidateSHA: evidence.CandidateSHA, AuthoritativeMainSHA: evidence.AuthoritativeMainSHA, EnvironmentIdentity: evidence.EnvironmentIdentity, SnapshotSHA256: hash, DeploymentLockActive: boolPtr(true), TargetDBSessionsDrained: boolPtr(true), Components: components}
	return evidence
}

func boolPtr(value bool) *bool { return &value }
