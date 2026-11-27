package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
	mysqlDriver "github.com/go-sql-driver/mysql"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/prelaunchreset"
)

const (
	implementationBaseSHA    = "cd583d949b300cec2d3c87ca7b87a8e1de74bdc7"
	authoritativeBaseSHA     = "cc161ccf2ea38e6a5627ea56666c824e3e39f46b"
	confirmationPhrase       = "DELETE_PRELAUNCH_TEST_DATA"
	rehearsalConfirmation    = "DELETE_PRELAUNCH_REHEARSAL_TEST_DATA"
	guardSQLPath             = "migrations/verification/0030_prelaunch_empty_reset_guard.sql"
	legacyGuardSQLPath       = "migrations/verification/0023_prelaunch_authorized_legacy_guard.sql"
	authorizedDisposableUUID = "e2845f42-b9d5-11f1-b82a-2e76812429eb"
	currentStructuralSHA     = "54f1236659d6fe6fdbe11b170168137fcf6f940ab55fb95f2969be6551531208"
	legacyStructuralSHA      = "33854e8d908a62e615d5bfab7d2185766bca192505ae10157a5aecece53535b6"
	migrationsPath           = "migrations"
)

const currentTables = "admin_command_receipts admin_mfa_credentials admin_permissions admin_recovery_codes agent_commission_accounts agent_commission_entries agent_withdrawal_requests api_keys audit_logs billing_ingest_hold billing_ingest_state channel_credentials channel_mappings external_identities model_capabilities model_compatibility_checks model_pricing model_pricing_revisions outbox_events payment_fund_allocations payment_order_funds payment_orders payment_outflows recharge_codes referral_admin_audit_logs referral_daily_settlements referral_links referral_profiles referral_recovery_records referral_reversal_records referral_risk_events referral_rules request_logs risk_events risk_rules schema_migrations three_fund_commission_migrations transactions upstream_channels users wallets"

var databaseNamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,63}$`)
var fullSHA1Pattern = regexp.MustCompile(`^[0-9a-f]{40}$`)
var ownerRunner = runOwner
var postchecker = postcheck
var gitOutput = commandOutput
var currentAuthorizationTrust = productionAuthorizationTrust()

type result struct {
	Status         string   `json:"status"`
	Database       string   `json:"database"`
	CandidateSHA   string   `json:"candidate_sha"`
	Target         string   `json:"target"`
	BaseSHA        string   `json:"authoritative_main_sha,omitempty"`
	MySQLVersion   string   `json:"mysql_version,omitempty"`
	SnapshotSHA256 string   `json:"snapshot_sha256,omitempty"`
	EvidenceSHA256 string   `json:"evidence_sha256,omitempty"`
	GuardSQLSHA256 string   `json:"guard_sql_sha256,omitempty"`
	MigrationCount int      `json:"migration_count,omitempty"`
	Phases         []string `json:"phases"`
	FailurePhase   string   `json:"failure_phase,omitempty"`
	GeneratedAt    string   `json:"generated_at"`
}

type options struct {
	database, candidateSHA, confirmation, target, evidencePath, auditOutput, authorizationPath string
	dryRun, allowDirtyLocal                                                                    bool
	auditFile                                                                                  *os.File
}

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	opt, err := parseOptions(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	res := result{Status: "failed", Database: opt.database, CandidateSHA: opt.candidateSHA, Target: opt.target, Phases: []string{"input_validated"}, GeneratedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	opt.auditFile, err = claimAudit(opt)
	if err != nil {
		fmt.Fprintln(os.Stderr, "controlled rebuild audit output refused:", err)
		return 2
	}
	defer opt.auditFile.Close()
	if err := execute(context.Background(), opt, &res); err != nil {
		fmt.Fprintf(os.Stderr, "controlled rebuild failed in %s: %v\n", res.FailurePhase, err)
		_ = writeAudit(opt.auditFile, res)
		_ = json.NewEncoder(os.Stdout).Encode(res)
		return 2
	}
	res.Status = "succeeded"
	if err := writeAudit(opt.auditFile, res); err != nil {
		res.Status = "failed"
		res.FailurePhase = "audit"
		fmt.Fprintln(os.Stderr, "controlled rebuild result could not be persisted")
		_ = json.NewEncoder(os.Stdout).Encode(res)
		return 2
	}
	_ = json.NewEncoder(os.Stdout).Encode(res)
	return 0
}

func parseOptions(args []string) (options, error) {
	var opt options
	fs := flag.NewFlagSet("prelaunch-rebuild", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.StringVar(&opt.database, "database", "", "exact disposable database name")
	fs.StringVar(&opt.candidateSHA, "candidate-sha", "", "full authorized candidate SHA")
	fs.StringVar(&opt.confirmation, "confirm", "", "exact destructive confirmation phrase")
	fs.StringVar(&opt.target, "target", "", "stable environment name")
	fs.StringVar(&opt.evidencePath, "evidence", "", "fresh operational evidence JSON")
	fs.StringVar(&opt.auditOutput, "audit-output", "", "sanitized phase record JSON")
	fs.StringVar(&opt.authorizationPath, "authorization", "", "offline signed one-time authorization grant")
	fs.BoolVar(&opt.dryRun, "dry-run", false, "run identical preflight without DDL")
	fs.BoolVar(&opt.allowDirtyLocal, "allow-dirty-local-disposable", false, "permit a dirty source tree only for local-disposable testing")
	if err := fs.Parse(args); err != nil {
		return opt, err
	}
	return opt, validateOptions(opt)
}

func validateOptions(opt options) error {
	if !databaseNamePattern.MatchString(opt.database) {
		return errors.New("--database must be one exact safe MySQL identifier")
	}
	if !fullSHA1Pattern.MatchString(opt.candidateSHA) {
		return errors.New("--candidate-sha must be one full lowercase Git SHA")
	}
	if strings.TrimSpace(opt.target) == "" || strings.TrimSpace(opt.evidencePath) == "" || strings.TrimSpace(opt.auditOutput) == "" {
		return errors.New("--target, --evidence and --audit-output are required")
	}
	switch opt.target {
	case "local-disposable":
		if opt.confirmation != confirmationPhrase {
			return errors.New("--confirm phrase mismatch")
		}
	case "prelaunch-rehearsal":
		if opt.confirmation != rehearsalConfirmation {
			return errors.New("--confirm phrase mismatch")
		}
		if opt.allowDirtyLocal {
			return errors.New("--allow-dirty-local-disposable is limited to local-disposable")
		}
		if strings.TrimSpace(opt.authorizationPath) == "" {
			return errors.New("--authorization is required for prelaunch-rehearsal")
		}
	default:
		return errors.New("--target must be local-disposable or prelaunch-rehearsal")
	}
	return nil
}

func execute(parent context.Context, opt options, res *result) error {
	return executeWithTrust(parent, opt, res, currentAuthorizationTrust)
}

func executeWithTrust(parent context.Context, opt options, res *result, trust authorizationTrust) error {
	if err := validateOptions(opt); err != nil {
		res.FailurePhase = "preflight"
		return err
	}
	if opt.auditFile == nil {
		var err error
		opt.auditFile, err = claimAudit(opt)
		if err != nil {
			res.FailurePhase = "audit"
			return err
		}
		defer opt.auditFile.Close()
	}
	head, err := gitOutput("git", "rev-parse", "HEAD")
	if err != nil || head != opt.candidateSHA {
		res.FailurePhase = "preflight"
		return errors.New("current Git HEAD does not match --candidate-sha")
	}
	dirty, err := gitOutput("git", "status", "--porcelain")
	if err != nil {
		res.FailurePhase = "preflight"
		return errors.New("read Git status")
	}
	if dirty != "" && !opt.allowDirtyLocal {
		res.FailurePhase = "preflight"
		return errors.New("source tree is dirty")
	}
	if opt.target == "prelaunch-rehearsal" {
		if _, err := gitOutput("git", "merge-base", "--is-ancestor", authoritativeBaseSHA, opt.candidateSHA); err != nil {
			res.FailurePhase = "preflight"
			return errors.New("authoritative main is not an ancestor of candidate")
		}
		res.BaseSHA = authoritativeBaseSHA
	}
	dsn := strings.TrimSpace(os.Getenv("MYSQL_DSN"))
	if dsn == "" {
		res.FailurePhase = "preflight"
		return errors.New("MYSQL_DSN is required")
	}
	cfg, err := mysqlDriver.ParseDSN(dsn)
	if err != nil {
		res.FailurePhase = "preflight"
		return errors.New("MYSQL_DSN is invalid")
	}
	if cfg.DBName != opt.database {
		res.FailurePhase = "preflight"
		return errors.New("MYSQL_DSN database does not match --database")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		res.FailurePhase = "preflight"
		return errors.New("open target database")
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	var actualDB, version, serverUUID string
	var targetConnectionID int64
	if err := db.QueryRowContext(ctx, "SELECT DATABASE(), VERSION(), @@server_uuid, CONNECTION_ID()").Scan(&actualDB, &version, &serverUUID, &targetConnectionID); err != nil {
		res.FailurePhase = "preflight"
		return errors.New("query target identity")
	}
	if actualDB != opt.database {
		res.FailurePhase = "preflight"
		return errors.New("connected database does not match --database")
	}
	if !strings.HasPrefix(version, "8.4.11") {
		res.FailurePhase = "preflight"
		return errors.New("MySQL server must be 8.4.11")
	}
	res.MySQLVersion = version
	snapshot, evidence, err := loadPreflight(ctx, db, opt)
	if err != nil {
		res.FailurePhase = "preflight"
		return err
	}
	res.SnapshotSHA256 = prelaunchreset.SnapshotHash(snapshot)
	res.EvidenceSHA256, _ = fileSHA(opt.evidencePath)
	serviceDir, rootErr := businessAPIRoot()
	if rootErr != nil {
		res.FailurePhase = "preflight"
		return errors.New("locate business API root")
	}
	guardPath := guardSQLPath
	if snapshot.SourceSchema == "legacy-0023" {
		guardPath = legacyGuardSQLPath
	}
	res.GuardSQLSHA256, _ = fileSHA(filepath.Join(serviceDir, guardPath))
	if evidence.CandidateSHA != opt.candidateSHA {
		res.FailurePhase = "preflight"
		return errors.New("operational evidence candidate SHA mismatch")
	}
	if evidence.EnvironmentIdentity != serverUUID {
		res.FailurePhase = "preflight"
		return errors.New("operational evidence environment identity mismatch")
	}
	if opt.target == "prelaunch-rehearsal" && evidence.AuthoritativeMainSHA != authoritativeBaseSHA {
		res.FailurePhase = "preflight"
		return errors.New("operational evidence authoritative main mismatch")
	}
	report := prelaunchreset.Evaluate(snapshot, evidence, time.Now().UTC(), prelaunchreset.MaxEvidenceAge)
	if report.Decision != "eligible_for_manual_reset_review" {
		res.FailurePhase = "preflight"
		return fmt.Errorf("guard refused with %d reason(s)", len(report.Reasons))
	}
	var grant signedGrant
	if opt.target == "prelaunch-rehearsal" {
		grant, err = readSignedGrant(opt.authorizationPath, trust, grantPayload{
			Target: opt.target, DatabaseName: opt.database, ServerUUID: serverUUID,
			CandidateSHA: opt.candidateSHA, AuthoritativeMainSHA: authoritativeBaseSHA,
			SnapshotSHA256: res.SnapshotSHA256, EvidenceSHA256: res.EvidenceSHA256,
		}, time.Now().UTC())
		if err != nil {
			res.FailurePhase = "preflight"
			return err
		}
	}
	if opt.target == "prelaunch-rehearsal" && !opt.dryRun && !disposableRehearsalTarget(opt.database, cfg, serverUUID) {
		res.FailurePhase = "preflight"
		return errors.New("rehearsal execution requires independently verifiable authorization; this candidate only executes against isolated disposable databases")
	}
	res.Phases = append(res.Phases, "preflight_passed")
	if err := writeAudit(opt.auditFile, *res); err != nil {
		res.FailurePhase = "preflight"
		return errors.New("persist sanitized preflight record")
	}
	if opt.dryRun {
		res.Phases = append(res.Phases, "dry_run_complete")
		if err := writeAudit(opt.auditFile, *res); err != nil {
			res.FailurePhase = "audit"
			return errors.New("persist dry-run record")
		}
		return nil
	}
	adminCfg := *cfg
	adminCfg.DBName = ""
	adminCfg.MultiStatements = false
	admin, err := sql.Open("mysql", adminCfg.FormatDSN())
	if err != nil {
		res.FailurePhase = "recreate"
		return errors.New("open MySQL administration connection")
	}
	defer admin.Close()
	ddlCtx, ddlCancel := context.WithTimeout(parent, 30*time.Second)
	defer ddlCancel()
	adminConn, err := admin.Conn(ddlCtx)
	if err != nil {
		res.FailurePhase = "recreate"
		return errors.New("pin MySQL administration connection")
	}
	defer adminConn.Close()
	if opt.target == "prelaunch-rehearsal" {
		var acquired int
		lockName := "unaapi-prelaunch-rebuild:" + opt.database
		if err := adminConn.QueryRowContext(ddlCtx, "SELECT GET_LOCK(?, 0)", lockName).Scan(&acquired); err != nil || acquired != 1 {
			res.FailurePhase = "recreate"
			return errors.New("exclusive rebuild lock unavailable")
		}
		defer adminConn.ExecContext(context.Background(), "SELECT RELEASE_LOCK(?)", lockName)
	}
	var reboundUUID string
	if err := adminConn.QueryRowContext(ddlCtx, "SELECT @@server_uuid").Scan(&reboundUUID); err != nil || reboundUUID != serverUUID {
		res.FailurePhase = "recreate"
		return errors.New("MySQL server identity changed before DDL")
	}
	var reboundDB string
	if err := adminConn.QueryRowContext(ddlCtx, "SELECT schema_name FROM information_schema.schemata WHERE schema_name=?", opt.database).Scan(&reboundDB); err != nil || reboundDB != opt.database {
		res.FailurePhase = "recreate"
		return errors.New("exact target database disappeared before DDL")
	}
	if opt.target == "prelaunch-rehearsal" {
		if err := finalRehearsalCheck(ddlCtx, db, adminConn, opt, serverUUID, targetConnectionID, res.SnapshotSHA256, res.EvidenceSHA256); err != nil {
			res.FailurePhase = "recreate"
			return err
		}
		rechecked, err := readSignedGrant(opt.authorizationPath, trust, grant.Grant, time.Now().UTC())
		if err != nil || rechecked != grant {
			res.FailurePhase = "recreate"
			return errors.New("authorization grant changed or expired before DDL")
		}
		if err := claimGrantReceipt(trust, grant); err != nil {
			res.FailurePhase = "recreate"
			return err
		}
		res.Phases = append(res.Phases, "final_pre_ddl_recheck_passed")
	}
	quoted := "`" + opt.database + "`"
	if _, err := adminConn.ExecContext(ddlCtx, "DROP DATABASE "+quoted); err != nil {
		res.FailurePhase = "recreate"
		return errors.New("drop exact target database")
	}
	if _, err := adminConn.ExecContext(ddlCtx, "CREATE DATABASE "+quoted+" CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci"); err != nil {
		res.FailurePhase = "recreate"
		return errors.New("create exact target database")
	}
	res.Phases = append(res.Phases, "database_recreated")
	if err := writeAudit(opt.auditFile, *res); err != nil {
		res.FailurePhase = "audit"
		return errors.New("persist database recreation record")
	}
	if err := ownerRunner("migrate", "go", "run", "./cmd/migrate", "--dir", migrationsPath); err != nil {
		res.FailurePhase = "migrate"
		return err
	}
	res.Phases = append(res.Phases, "migrations_applied")
	if err := writeAudit(opt.auditFile, *res); err != nil {
		res.FailurePhase = "audit"
		return errors.New("persist migration record")
	}
	if err := ownerRunner("admin bootstrap", "go", "run", "./cmd/admin-bootstrap"); err != nil {
		res.FailurePhase = "bootstrap"
		return err
	}
	res.Phases = append(res.Phases, "admin_bootstrapped")
	if err := writeAudit(opt.auditFile, *res); err != nil {
		res.FailurePhase = "audit"
		return errors.New("persist bootstrap record")
	}
	postDB, err := sql.Open("mysql", dsn)
	if err != nil {
		res.FailurePhase = "postcheck"
		return errors.New("open rebuilt database")
	}
	defer postDB.Close()
	postCtx, postCancel := context.WithTimeout(parent, 30*time.Second)
	defer postCancel()
	root, err := businessAPIRoot()
	if err != nil {
		res.FailurePhase = "postcheck"
		return errors.New("locate business API root")
	}
	count, err := postchecker(postCtx, postDB, filepath.Join(root, migrationsPath))
	if err != nil {
		res.FailurePhase = "postcheck"
		return err
	}
	res.MigrationCount = count
	res.Phases = append(res.Phases, "postcheck_passed")
	return nil
}

func commandOutput(name string, args ...string) (string, error) {
	raw, err := exec.Command(name, args...).Output()
	return strings.TrimSpace(string(raw)), err
}

func fileSHA(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func claimAudit(opt options) (*os.File, error) {
	repo, err := commandOutput("git", "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, errors.New("locate Git worktree")
	}
	repo, err = filepath.EvalSymlinks(repo)
	if err != nil {
		return nil, errors.New("resolve Git worktree")
	}
	canonical := func(path string) (string, error) {
		abs, err := filepath.Abs(path)
		if err != nil {
			return "", err
		}
		for parent := filepath.Dir(abs); ; parent = filepath.Dir(parent) {
			info, err := os.Lstat(parent)
			if err != nil {
				return "", err
			}
			if info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
				return "", errors.New("reparse point in parent path")
			}
			if filepath.Dir(parent) == parent {
				break
			}
		}
		parent, err := filepath.EvalSymlinks(filepath.Dir(abs))
		if err != nil {
			return "", err
		}
		return filepath.Join(parent, filepath.Base(abs)), nil
	}
	audit, err := canonical(opt.auditOutput)
	if err != nil {
		return nil, errors.New("audit parent must exist")
	}
	rel, err := filepath.Rel(repo, audit)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, errors.New("audit output must be outside Git worktree")
	}
	evidence, err := canonical(opt.evidencePath)
	if err != nil {
		return nil, errors.New("evidence parent must exist")
	}
	if _, err := os.Lstat(evidence); err == nil {
		evidence, err = filepath.EvalSymlinks(evidence)
		if err != nil {
			return nil, errors.New("resolve evidence input")
		}
	} else if !os.IsNotExist(err) {
		return nil, errors.New("inspect evidence input")
	}
	if strings.EqualFold(audit, evidence) {
		return nil, errors.New("audit output must differ from evidence input")
	}
	file, err := os.OpenFile(audit, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, errors.New("audit output must be a new file")
	}
	return file, nil
}

func writeAudit(file *os.File, value result) error {
	value.GeneratedAt = time.Now().UTC().Format(time.RFC3339Nano)
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if err := file.Truncate(0); err != nil {
		return err
	}
	if _, err := file.Seek(0, 0); err != nil {
		return err
	}
	if _, err := file.Write(append(raw, '\n')); err != nil {
		return err
	}
	return file.Sync()
}

func disposableRehearsalTarget(database string, cfg *mysqlDriver.Config, serverUUID string) bool {
	return serverUUID == authorizedDisposableUUID && strings.HasPrefix(database, "unaapi_batch5_") && cfg.Net == "tcp" && strings.HasPrefix(cfg.Addr, "127.0.0.1:")
}

func loadPreflight(ctx context.Context, db *sql.DB, opt options) (prelaunchreset.Snapshot, prelaunchreset.Evidence, error) {
	root, err := businessAPIRoot()
	if err != nil {
		return prelaunchreset.Snapshot{}, prelaunchreset.Evidence{}, errors.New("locate business API root")
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelReadCommitted})
	if err != nil {
		return prelaunchreset.Snapshot{}, prelaunchreset.Evidence{}, errors.New("begin read-only guard")
	}
	defer tx.Rollback()
	guardPath, sourceSchema, err := selectGuardSQL(ctx, tx, root, opt.target)
	if err != nil {
		return prelaunchreset.Snapshot{}, prelaunchreset.Evidence{}, err
	}
	rawSQL, err := os.ReadFile(filepath.Join(root, guardPath))
	if err != nil {
		return prelaunchreset.Snapshot{}, prelaunchreset.Evidence{}, errors.New("read guard SQL")
	}
	if err := prelaunchreset.ValidateReadOnlySQL(string(rawSQL)); err != nil {
		return prelaunchreset.Snapshot{}, prelaunchreset.Evidence{}, err
	}
	rows, err := tx.QueryContext(ctx, string(rawSQL))
	if err != nil {
		return prelaunchreset.Snapshot{}, prelaunchreset.Evidence{}, errors.New("execute current-schema guard")
	}
	defer rows.Close()
	snapshot := prelaunchreset.Snapshot{Target: opt.target, DatabaseName: opt.database, SourceSchema: sourceSchema}
	for rows.Next() {
		var metric prelaunchreset.Metric
		if err := rows.Scan(&metric.Name, &metric.RowCount, &metric.Amount, &metric.Unit); err != nil {
			return snapshot, prelaunchreset.Evidence{}, errors.New("scan guard aggregate")
		}
		snapshot.Metrics = append(snapshot.Metrics, metric)
	}
	if err := rows.Err(); err != nil {
		return snapshot, prelaunchreset.Evidence{}, errors.New("read guard aggregates")
	}
	if err := rows.Close(); err != nil {
		return snapshot, prelaunchreset.Evidence{}, errors.New("close guard aggregates")
	}
	if opt.target == "prelaunch-rehearsal" {
		for _, query := range []struct{ name, sql string }{
			{"cross.newapi_tokens", "SELECT COUNT(*) FROM new_api.tokens"},
			{"cross.newapi_token_provisions", "SELECT COUNT(*) FROM new_api.una_token_provisions"},
			{"cross.newapi_nonservice_users", "SELECT COUNT(*) FROM new_api.users WHERE COALESCE(role,0)<>100 OR COALESCE(status,0)<>1"},
			{"cross.newapi_service_users", "SELECT COUNT(*) FROM new_api.users WHERE role=100 AND status=1"},
			{"cross.newapi_quota_data", "SELECT COUNT(*) FROM new_api.quota_data"},
			{"cross.newapi_usage_logs", "SELECT COUNT(*) FROM new_api.logs"},
		} {
			var count int64
			if err := tx.QueryRowContext(ctx, query.sql).Scan(&count); err != nil {
				return snapshot, prelaunchreset.Evidence{}, errors.New("read cross-service identity state")
			}
			snapshot.Metrics = append(snapshot.Metrics, prelaunchreset.Metric{Name: query.name, RowCount: count, Amount: "0", Unit: "rows"})
		}
		var serviceUsers int64
		var quota, usedQuota string
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*), CAST(COALESCE(SUM(quota),0) AS CHAR), CAST(COALESCE(SUM(used_quota),0) AS CHAR) FROM new_api.users WHERE role=100 AND status=1").Scan(&serviceUsers, &quota, &usedQuota); err != nil {
			return snapshot, prelaunchreset.Evidence{}, errors.New("read NewAPI service quota state")
		}
		snapshot.Metrics = append(snapshot.Metrics, prelaunchreset.Metric{Name: "cross.newapi_service_quota", RowCount: serviceUsers, Amount: quota, Unit: "quota"}, prelaunchreset.Metric{Name: "cross.newapi_used_quota", RowCount: serviceUsers, Amount: usedQuota, Unit: "quota"})
	}
	rawEvidence, err := os.ReadFile(opt.evidencePath)
	if err != nil {
		return snapshot, prelaunchreset.Evidence{}, errors.New("read operational evidence")
	}
	var evidence prelaunchreset.Evidence
	if err := json.Unmarshal(rawEvidence, &evidence); err != nil {
		return snapshot, evidence, errors.New("decode operational evidence")
	}
	return snapshot, evidence, nil
}

func selectGuardSQL(ctx context.Context, tx *sql.Tx, root, target string) (string, string, error) {
	if target != "prelaunch-rehearsal" {
		return guardSQLPath, "", nil
	}
	expected, err := migrationNames(filepath.Join(root, migrationsPath))
	if err != nil || len(expected) != 34 {
		return "", "", errors.New("list supported migrations")
	}
	rows, err := tx.QueryContext(ctx, "SELECT version FROM schema_migrations ORDER BY version")
	if err != nil {
		return "", "", errors.New("read current migration ledger")
	}
	var actual []string
	for rows.Next() {
		var version string
		if err := rows.Scan(&version); err != nil {
			rows.Close()
			return "", "", errors.New("scan migration ledger")
		}
		actual = append(actual, version)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return "", "", errors.New("read migration ledger")
	}
	rows.Close()
	const legacyTables = "admin_command_receipts admin_mfa_credentials admin_recovery_codes agent_commission_accounts agent_commission_entries agent_withdrawal_requests api_keys audit_logs billing_ingest_hold billing_ingest_state channel_credentials channel_mappings model_capabilities model_pricing model_pricing_revisions outbox_events payment_orders promo_accounts promo_ledger_entries rebate_accruals rebate_release_events referral_admin_audit_logs referral_links referral_profiles referral_recovery_records referral_reversal_records referral_risk_events referral_rules request_logs risk_events risk_rules schema_migrations transactions upstream_channels users wallets"
	guardPath, sourceSchema, approvedTables := "", "", ""
	switch {
	case strings.Join(actual, "\n") == strings.Join(expected, "\n"):
		guardPath, sourceSchema, approvedTables = guardSQLPath, "current-0032", currentTables
	case len(actual) == 25 && actual[24] == "0023_referral_risk_seed.sql" && strings.Join(actual, "\n") == strings.Join(expected[:25], "\n"):
		guardPath, sourceSchema, approvedTables = legacyGuardSQLPath, "legacy-0023", legacyTables
	default:
		return "", "", errors.New("unsupported migration ledger")
	}
	rows, err = tx.QueryContext(ctx, "SELECT table_name FROM information_schema.tables WHERE table_schema=DATABASE() ORDER BY table_name")
	if err != nil {
		return "", "", errors.New("read target table inventory")
	}
	var tables []string
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			rows.Close()
			return "", "", errors.New("scan target table inventory")
		}
		tables = append(tables, table)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return "", "", errors.New("read target table inventory")
	}
	rows.Close()
	if strings.Join(tables, " ") != approvedTables {
		return "", "", errors.New("target table inventory differs from approved shape")
	}
	for _, query := range []string{
		"SELECT COUNT(*) FROM information_schema.routines WHERE routine_schema=DATABASE()",
		"SELECT COUNT(*) FROM information_schema.triggers WHERE trigger_schema=DATABASE()",
		"SELECT COUNT(*) FROM information_schema.events WHERE event_schema=DATABASE()",
	} {
		var count int64
		if err := tx.QueryRowContext(ctx, query).Scan(&count); err != nil || count != 0 {
			return "", "", errors.New("target has unapproved database objects")
		}
	}
	shapeSHA, err := structuralInventorySHA(ctx, tx)
	if err != nil {
		return "", "", err
	}
	wantSHA := currentStructuralSHA
	if sourceSchema == "legacy-0023" {
		wantSHA = legacyStructuralSHA
	}
	if shapeSHA != wantSHA {
		return "", "", errors.New("target column, index or constraint inventory differs from approved migration shape")
	}
	return guardPath, sourceSchema, nil
}

func finalRehearsalCheck(ctx context.Context, db *sql.DB, admin *sql.Conn, opt options, serverUUID string, targetConnectionID int64, snapshotSHA, evidenceSHA string) error {
	var actualDB, reboundUUID string
	var reboundConnectionID int64
	if err := db.QueryRowContext(ctx, "SELECT DATABASE(), @@server_uuid, CONNECTION_ID()").Scan(&actualDB, &reboundUUID, &reboundConnectionID); err != nil || actualDB != opt.database || reboundUUID != serverUUID || (opt.target == "prelaunch-rehearsal" && reboundUUID != authorizedDisposableUUID) || reboundConnectionID != targetConnectionID {
		return errors.New("target identity changed before DDL")
	}
	var pendingMetadataLocks int
	if err := admin.QueryRowContext(ctx, "SELECT COUNT(*) FROM performance_schema.metadata_locks WHERE OBJECT_SCHEMA=? AND LOCK_STATUS='PENDING'", opt.database).Scan(&pendingMetadataLocks); err != nil || pendingMetadataLocks != 0 {
		return errors.New("target database metadata locks are not drained")
	}
	snapshot, evidence, err := loadPreflight(ctx, db, opt)
	if err != nil {
		return errors.New("repeat current-schema guard before DDL")
	}
	currentEvidenceSHA, err := fileSHA(opt.evidencePath)
	if err != nil || currentEvidenceSHA != evidenceSHA || prelaunchreset.SnapshotHash(snapshot) != snapshotSHA {
		return errors.New("snapshot or evidence changed before DDL")
	}
	if evidence.CandidateSHA != opt.candidateSHA || evidence.AuthoritativeMainSHA != authoritativeBaseSHA || evidence.EnvironmentIdentity != serverUUID {
		return errors.New("evidence binding changed before DDL")
	}
	if report := prelaunchreset.Evaluate(snapshot, evidence, time.Now().UTC(), prelaunchreset.MaxEvidenceAge); report.Decision != "eligible_for_manual_reset_review" {
		return errors.New("evidence or quiescence expired before DDL")
	}
	var otherSessions int
	if err := admin.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.processlist WHERE DB=? AND ID<>?", opt.database, targetConnectionID).Scan(&otherSessions); err != nil || otherSessions != 0 {
		return errors.New("target database sessions are not drained")
	}
	return nil
}

func runOwner(name, command string, args ...string) error {
	cmd := exec.Command(command, args...)
	cmd.Env = os.Environ()
	root, err := businessAPIRoot()
	if err != nil {
		return fmt.Errorf("%s owner root unavailable", name)
	}
	cmd.Dir = root
	if output, err := cmd.CombinedOutput(); err != nil {
		_ = output
		return fmt.Errorf("%s owner failed", name)
	}
	return nil
}

func businessAPIRoot() (string, error) {
	repo, err := commandOutput("git", "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	return filepath.Join(repo, "services", "business-api"), nil
}

func migrationNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".sql") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

func postcheck(ctx context.Context, db *sql.DB, migrationsDir string) (int, error) {
	expected, err := migrationNames(migrationsDir)
	if err != nil {
		return 0, errors.New("list original migrations")
	}
	rows, err := db.QueryContext(ctx, "SELECT version FROM schema_migrations ORDER BY version")
	if err != nil {
		return 0, errors.New("read migration ledger")
	}
	var actual []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return 0, errors.New("scan migration ledger")
		}
		actual = append(actual, name)
	}
	rows.Close()
	if len(expected) != 34 || strings.Join(actual, "\n") != strings.Join(expected, "\n") {
		return len(actual), fmt.Errorf("migration ledger mismatch: got %d, want 34 exact filenames", len(actual))
	}
	for _, table := range []string{"promo_accounts", "promo_ledger_entries", "rebate_accruals", "rebate_release_events"} {
		var n int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name=?", table).Scan(&n); err != nil || n != 0 {
			return len(actual), errors.New("retired table remains")
		}
	}
	for _, table := range []string{"wallets", "transactions", "payment_order_funds", "payment_fund_allocations", "payment_outflows", "referral_daily_settlements", "referral_risk_events", "three_fund_commission_migrations"} {
		var n int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name=?", table).Scan(&n); err != nil || n != 1 {
			return len(actual), errors.New("required current table missing")
		}
	}
	var users, admins int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*), COALESCE(SUM(role='admin' AND status='active'),0) FROM users").Scan(&users, &admins); err != nil || users != 1 || admins != 1 {
		return len(actual), errors.New("bootstrap administrator postcondition failed")
	}
	var tables []string
	tableRows, err := db.QueryContext(ctx, "SELECT table_name FROM information_schema.tables WHERE table_schema=DATABASE() AND table_type='BASE TABLE' ORDER BY table_name")
	if err != nil {
		return len(actual), errors.New("list rebuilt tables")
	}
	for tableRows.Next() {
		var table string
		if err := tableRows.Scan(&table); err != nil {
			tableRows.Close()
			return len(actual), errors.New("scan rebuilt tables")
		}
		tables = append(tables, table)
	}
	tableRows.Close()
	allowed := map[string]bool{"schema_migrations": true, "users": true, "referral_rules": true, "risk_rules": true}
	for _, table := range tables {
		if allowed[table] {
			continue
		}
		var n int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM `"+table+"`").Scan(&n); err != nil || n != 0 {
			return len(actual), errors.New("business-data or wallet-invariant postcondition failed")
		}
	}
	var referralRules, riskRules int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM referral_rules").Scan(&referralRules); err != nil || referralRules != 1 {
		return len(actual), errors.New("referral rule seed postcondition failed")
	}
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM risk_rules").Scan(&riskRules); err != nil || riskRules != 15 {
		return len(actual), errors.New("risk rule seed postcondition failed")
	}
	return len(actual), nil
}
