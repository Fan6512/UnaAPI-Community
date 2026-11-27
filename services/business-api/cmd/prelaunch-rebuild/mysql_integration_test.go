package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
	mysqlDriver "github.com/go-sql-driver/mysql"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/prelaunchreset"
)

func TestControlledRebuildMySQL84Matrix(t *testing.T) {
	dsn := os.Getenv("UNAAPI_REBUILD_TEST_DSN")
	if dsn == "" {
		t.Skip("UNAAPI_REBUILD_TEST_DSN is not set")
	}
	originalGitOutput := gitOutput
	gitOutput = func(name string, args ...string) (string, error) {
		if name == "git" && len(args) > 0 {
			if args[0] == "rev-parse" && len(args) == 2 && args[1] == "HEAD" {
				return authoritativeBaseSHA, nil
			}
			if args[0] == "status" {
				return "", nil
			}
		}
		return originalGitOutput(name, args...)
	}
	defer func() { gitOutput = originalGitOutput }()
	t.Setenv("MYSQL_DSN", dsn)
	cfg, err := mysqlDriver.ParseDSN(dsn)
	if err != nil || !strings.HasPrefix(cfg.DBName, "unaapi_batch5_") {
		t.Fatal("test DSN must name an isolated unaapi_batch5_ database")
	}
	adminCfg := *cfg
	adminCfg.DBName = ""
	admin, err := sql.Open("mysql", adminCfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	var newAPIExists int
	if err := admin.QueryRow("SELECT COUNT(*) FROM information_schema.schemata WHERE schema_name='new_api'").Scan(&newAPIExists); err != nil || newAPIExists != 0 {
		t.Fatalf("dedicated test new_api database must not preexist: %d %v", newAPIExists, err)
	}
	if _, err := admin.Exec("CREATE DATABASE new_api"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		defer admin.Close()
		if _, err := admin.Exec("DROP DATABASE new_api"); err != nil {
			t.Errorf("drop task-owned new_api fixture: %v", err)
		}
	})
	for _, query := range []string{"CREATE TABLE new_api.tokens(id INT PRIMARY KEY)", "CREATE TABLE new_api.una_token_provisions(id INT PRIMARY KEY)", "CREATE TABLE new_api.users(id INT PRIMARY KEY, role INT NOT NULL, status INT NOT NULL, quota BIGINT NOT NULL, used_quota BIGINT NOT NULL)", "CREATE TABLE new_api.quota_data(id INT PRIMARY KEY)", "CREATE TABLE new_api.logs(id INT PRIMARY KEY)", "CREATE TABLE new_api.matrix_sentinel(id INT PRIMARY KEY)", "INSERT INTO new_api.users VALUES(1,100,1,100000000,0)", "INSERT INTO new_api.matrix_sentinel VALUES(53)"} {
		if _, err := admin.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	receiptDir := filepath.Join(root, "consumed")
	if err := os.Mkdir(receiptDir, 0700); err != nil {
		t.Fatal(err)
	}
	originalTrust := currentAuthorizationTrust
	currentAuthorizationTrust = authorizationTrust{publicKey: publicKey, receiptDir: receiptDir}
	defer func() { currentAuthorizationTrust = originalTrust }()
	email := filepath.Join(root, "admin-email")
	password := filepath.Join(root, "admin-password")
	if err := os.WriteFile(email, []byte("batch5@example.invalid\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(password, []byte("Disposable-Only-Password-52!\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ADMIN_BOOTSTRAP_EMAIL_FILE", email)
	t.Setenv("ADMIN_BOOTSTRAP_PASSWORD_FILE", password)

	reset := func() {
		t.Helper()
		adminCfg := *cfg
		adminCfg.DBName = ""
		admin, err := sql.Open("mysql", adminCfg.FormatDSN())
		if err != nil {
			t.Fatal(err)
		}
		defer admin.Close()
		quoted := "`" + cfg.DBName + "`"
		if _, err = admin.Exec("DROP DATABASE IF EXISTS " + quoted); err != nil {
			t.Fatal(err)
		}
		if _, err = admin.Exec("CREATE DATABASE " + quoted + " CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci"); err != nil {
			t.Fatal(err)
		}
		if err = runOwner("migrate", "go", "run", "./cmd/migrate", "--dir", migrationsPath); err != nil {
			t.Fatal(err)
		}
		fingerprintDB, err := sql.Open("mysql", dsn)
		if err != nil {
			t.Fatal(err)
		}
		tx, err := fingerprintDB.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		fingerprint, err := structuralInventorySHA(context.Background(), tx)
		_ = tx.Rollback()
		_ = fingerprintDB.Close()
		if err != nil {
			t.Fatal(err)
		}
		t.Log("current-0032 structural SHA-256:", fingerprint)
		if fingerprint != currentStructuralSHA {
			t.Fatal("current migration structural manifest drift")
		}
	}
	baseOpt := options{database: cfg.DBName, candidateSHA: authoritativeBaseSHA, confirmation: confirmationPhrase, target: "local-disposable", allowDirtyLocal: true}
	evidence := func(t *testing.T, opt options, mutate func(*prelaunchreset.Evidence)) options {
		t.Helper()
		opt.evidencePath = filepath.Join(root, strings.ReplaceAll(t.Name(), "/", "-")+"-evidence.json")
		opt.auditOutput = filepath.Join(root, strings.ReplaceAll(t.Name(), "/", "-")+"-audit.json")
		if err := os.WriteFile(opt.evidencePath, []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("mysql", dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		snapshot, _, err := loadPreflight(context.Background(), db, opt)
		if err != nil {
			t.Fatal(err)
		}
		var uuid string
		if err = db.QueryRow("SELECT @@server_uuid").Scan(&uuid); err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		value := prelaunchreset.Evidence{Schema: prelaunchreset.EvidenceSchema, Target: opt.target, DatabaseName: opt.database, CandidateSHA: opt.candidateSHA, EnvironmentIdentity: uuid, SnapshotSHA256: prelaunchreset.SnapshotHash(snapshot), ObservedAt: now.Add(-time.Minute), ExpiresAt: now.Add(20 * time.Minute), AttestedBy: "disposable-matrix", Sources: prelaunchreset.EvidenceSources{UserClassification: "isolated fixture", PaymentGateway: "disabled", Traffic: "loopback only"}, RealUsersEverExisted: boolValue(false), RealPaymentsEverReceived: boolValue(false), RealRechargesEverCredited: boolValue(false), RealFundsEverHeld: boolValue(false), PublicTrafficEverServed: boolValue(false), PublicIngressEnabled: boolValue(false), PaymentCapabilityEnabled: boolValue(false)}
		if opt.target == "prelaunch-rehearsal" {
			value.Schema = prelaunchreset.RehearsalEvidenceSchema
			value.AuthoritativeMainSHA = authoritativeBaseSHA
			hash := value.SnapshotSHA256
			source := func(ref string) *prelaunchreset.EvidenceSource {
				return &prelaunchreset.EvidenceSource{SourceRef: ref, SHA256: strings.Repeat("a", 64), AttestedBy: "synthetic-disposable-producer", ObservedAt: now.Add(-time.Minute), ExpiresAt: now.Add(20 * time.Minute), Target: opt.target, DatabaseName: opt.database, CandidateSHA: opt.candidateSHA, AuthoritativeMainSHA: authoritativeBaseSHA, EnvironmentIdentity: uuid, SnapshotSHA256: hash}
			}
			value.Sources.ServiceControl = source("synthetic/service-control")
			value.Sources.IngressControl = source("synthetic/ingress-control")
			value.Sources.PaymentControl = source("synthetic/payment-control")
			value.Sources.HistoricalBusiness = source("synthetic/historical-business")
			value.Sources.DestructionApproval = source("synthetic/destruction-approval")
			value.Sources.DataDisposition = source("synthetic/data-disposition")
			value.Authorization = &prelaunchreset.RebuildAuthorization{Purpose: "development-acceptance", DestroyDatabase: opt.database, DevelopmentAcceptanceApproved: boolValue(true), DataDestructionApproved: boolValue(true), FundsObligationsCleared: boolValue(true), RequiredRetentionPlanApproved: boolValue(true), CrossServiceDispositionComplete: boolValue(true)}
			for _, id := range []string{"business-api", "referral-settlement", "outbox", "billing", "payment-recharge", "outflow-withdrawal", "deployment-migration", "public-ingress", "payment-capability"} {
				value.Quiescence = ensureQuiescence(value.Quiescence, value, now)
				value.Quiescence.Components = append(value.Quiescence.Components, prelaunchreset.QuiescenceComponent{ID: id, ActiveReplicas: int64Value(0), SourceRef: "synthetic/component/" + id, SHA256: strings.Repeat("b", 64)})
			}
		}
		if mutate != nil {
			mutate(&value)
		}
		raw, _ := json.Marshal(value)
		if err = os.WriteFile(opt.evidencePath, raw, 0600); err != nil {
			t.Fatal(err)
		}
		if opt.target == "prelaunch-rehearsal" {
			opt.authorizationPath = filepath.Join(root, strings.ReplaceAll(t.Name(), "/", "-")+"-authorization.json")
			evidenceSum, err := fileSHA(opt.evidencePath)
			if err != nil {
				t.Fatal(err)
			}
			id := make([]byte, 16)
			if _, err := rand.Read(id); err != nil {
				t.Fatal(err)
			}
			grant := grantPayload{Version: "unaapi.prelaunch-rebuild-grant.v1", GrantID: hex.EncodeToString(id), Target: opt.target, DatabaseName: opt.database, ServerUUID: uuid, CandidateSHA: opt.candidateSHA, AuthoritativeMainSHA: authoritativeBaseSHA, SnapshotSHA256: value.SnapshotSHA256, EvidenceSHA256: evidenceSum, DestroyScope: "database:" + opt.database, IssuedAt: now.Add(-time.Minute), ExpiresAt: now.Add(20 * time.Minute)}
			message, _ := json.Marshal(grant)
			signed, _ := json.Marshal(signedGrant{Grant: grant, Signature: hex.EncodeToString(ed25519.Sign(privateKey, message))})
			if err := os.WriteFile(opt.authorizationPath, signed, 0600); err != nil {
				t.Fatal(err)
			}
		}
		return opt
	}
	sentinel := func(t *testing.T) *sql.DB {
		t.Helper()
		db, err := sql.Open("mysql", dsn)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec("CREATE TABLE matrix_sentinel(id INT PRIMARY KEY)"); err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec("INSERT INTO matrix_sentinel VALUES(1)"); err != nil {
			t.Fatal(err)
		}
		return db
	}
	assertSentinel := func(t *testing.T, db *sql.DB) {
		t.Helper()
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM matrix_sentinel").Scan(&n); err != nil || n != 1 {
			t.Fatal("preflight failure performed DDL")
		}
		if err := db.QueryRow("SELECT id FROM matrix_sentinel").Scan(&n); err != nil || n != 1 {
			t.Fatal("sentinel row changed")
		}
		if err := db.QueryRow("SELECT COUNT(*) FROM schema_migrations").Scan(&n); err != nil || n != 34 {
			t.Fatal("migration ledger changed")
		}
	}

	t.Run("input gates", func(t *testing.T) {
		reset()
		db := sentinel(t)
		defer db.Close()
		for _, args := range [][]string{
			{"--database", "bad*", "--candidate-sha", implementationBaseSHA, "--confirm", confirmationPhrase, "--target", "local-disposable", "--evidence", "x", "--audit-output", "x"},
			{"--database", cfg.DBName, "--candidate-sha", "deadbeef", "--confirm", confirmationPhrase, "--target", "local-disposable", "--evidence", "x", "--audit-output", "x"},
			{"--database", cfg.DBName, "--candidate-sha", implementationBaseSHA, "--confirm", "WRONG", "--target", "local-disposable", "--evidence", "x", "--audit-output", "x"},
		} {
			if _, err := parseOptions(args); err == nil {
				t.Fatal("unsafe input accepted")
			}
		}
		opt := baseOpt
		opt.database = cfg.DBName + "_wrong"
		opt.evidencePath = filepath.Join(root, "unused-evidence")
		opt.auditOutput = filepath.Join(root, "wrong-db-audit")
		res := result{}
		if execute(context.Background(), opt, &res) == nil {
			t.Fatal("DSN database mismatch accepted")
		}
		assertSentinel(t, db)
		opt = baseOpt
		opt.candidateSHA = strings.Repeat("0", 40)
		opt.evidencePath = filepath.Join(root, "unused-candidate-evidence")
		opt.auditOutput = filepath.Join(root, "wrong-candidate-audit")
		res = result{}
		if execute(context.Background(), opt, &res) == nil || res.FailurePhase != "preflight" {
			t.Fatal("full but wrong candidate SHA accepted")
		}
		assertSentinel(t, db)
	})
	t.Run("missing evidence zero DDL", func(t *testing.T) {
		reset()
		db := sentinel(t)
		defer db.Close()
		opt := baseOpt
		opt.evidencePath = filepath.Join(root, "missing")
		opt.auditOutput = filepath.Join(root, "missing-audit")
		res := result{}
		if execute(context.Background(), opt, &res) == nil {
			t.Fatal("missing evidence accepted")
		}
		assertSentinel(t, db)
	})
	t.Run("audit refusal zero DDL", func(t *testing.T) {
		for _, mode := range []string{"existing", "evidence", "worktree", "missing parent", "reparse parent"} {
			t.Run(mode, func(t *testing.T) {
				reset()
				db := sentinel(t)
				defer db.Close()
				opt := evidence(t, baseOpt, nil)
				evidenceBefore, err := os.ReadFile(opt.evidencePath)
				if err != nil {
					t.Fatal(err)
				}
				switch mode {
				case "existing":
					if err := os.WriteFile(opt.auditOutput, []byte("keep"), 0600); err != nil {
						t.Fatal(err)
					}
				case "evidence":
					opt.auditOutput = opt.evidencePath
				case "worktree":
					repo, err := commandOutput("git", "rev-parse", "--show-toplevel")
					if err != nil {
						t.Fatal(err)
					}
					opt.auditOutput = filepath.Join(repo, "matrix-"+strings.ReplaceAll(t.Name(), "/", "-")+".json")
					if _, err := os.Lstat(opt.auditOutput); !os.IsNotExist(err) {
						t.Fatal("worktree audit test path already exists")
					}
				case "missing parent":
					opt.auditOutput = filepath.Join(root, "missing-audit-parent", "audit.json")
				case "reparse parent":
					repo, err := commandOutput("git", "rev-parse", "--show-toplevel")
					if err != nil {
						t.Fatal(err)
					}
					link := filepath.Join(root, "worktree-link")
					if err := os.Symlink(repo, link); err != nil {
						if runtime.GOOS != "windows" {
							t.Skipf("directory symlink unavailable: %v", err)
						}
						command := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", "New-Item -ItemType Junction -Path $env:UNAAPI_LINK -Target $env:UNAAPI_TARGET -ErrorAction Stop | Out-Null")
						command.Env = append(os.Environ(), "UNAAPI_LINK="+link, "UNAAPI_TARGET="+repo)
						if output, junctionErr := command.CombinedOutput(); junctionErr != nil {
							t.Skipf("directory junction unavailable: %v: %s", junctionErr, output)
						}
					}
					t.Cleanup(func() { _ = os.Remove(link) })
					opt.auditOutput = filepath.Join(link, "matrix-audit.json")
				}
				res := result{}
				if execute(context.Background(), opt, &res) == nil || res.FailurePhase != "audit" {
					t.Fatal("unsafe audit output accepted")
				}
				assertSentinel(t, db)
				if mode == "existing" {
					if raw, err := os.ReadFile(opt.auditOutput); err != nil || string(raw) != "keep" {
						t.Fatal("existing audit changed")
					}
				}
				if raw, err := os.ReadFile(opt.evidencePath); err != nil || string(raw) != string(evidenceBefore) {
					t.Fatal("evidence input changed")
				}
				if mode == "worktree" {
					if _, err := os.Lstat(opt.auditOutput); !os.IsNotExist(err) {
						t.Fatal("worktree audit file created")
					}
				}
			})
		}
	})
	t.Run("unsafe evidence flags zero DDL", func(t *testing.T) {
		reset()
		db := sentinel(t)
		defer db.Close()
		for name, mutate := range map[string]func(*prelaunchreset.Evidence){
			"real users":         func(e *prelaunchreset.Evidence) { e.RealUsersEverExisted = boolValue(true) },
			"real payments":      func(e *prelaunchreset.Evidence) { e.RealPaymentsEverReceived = boolValue(true) },
			"real recharges":     func(e *prelaunchreset.Evidence) { e.RealRechargesEverCredited = boolValue(true) },
			"real funds":         func(e *prelaunchreset.Evidence) { e.RealFundsEverHeld = boolValue(true) },
			"public traffic":     func(e *prelaunchreset.Evidence) { e.PublicTrafficEverServed = boolValue(true) },
			"public ingress":     func(e *prelaunchreset.Evidence) { e.PublicIngressEnabled = boolValue(true) },
			"payment capability": func(e *prelaunchreset.Evidence) { e.PaymentCapabilityEnabled = boolValue(true) },
		} {
			t.Run(name, func(t *testing.T) {
				opt := evidence(t, baseOpt, mutate)
				res := result{}
				if execute(context.Background(), opt, &res) == nil {
					t.Fatal("unsafe evidence accepted")
				}
				assertSentinel(t, db)
			})
		}
	})
	t.Run("stale candidate UUID and snapshot zero DDL", func(t *testing.T) {
		for name, mutate := range map[string]func(*prelaunchreset.Evidence){
			"stale":     func(e *prelaunchreset.Evidence) { e.ObservedAt = time.Now().UTC().Add(-time.Hour) },
			"candidate": func(e *prelaunchreset.Evidence) { e.CandidateSHA = strings.Repeat("0", 40) },
			"UUID":      func(e *prelaunchreset.Evidence) { e.EnvironmentIdentity = "wrong-server" },
			"snapshot":  func(e *prelaunchreset.Evidence) { e.SnapshotSHA256 = strings.Repeat("0", 64) },
		} {
			t.Run(name, func(t *testing.T) {
				reset()
				db := sentinel(t)
				defer db.Close()
				opt := evidence(t, baseOpt, mutate)
				res := result{}
				if execute(context.Background(), opt, &res) == nil || res.FailurePhase != "preflight" {
					t.Fatalf("unsafe evidence accepted: %+v", res)
				}
				assertSentinel(t, db)
			})
		}
	})
	t.Run("valid dry run leaves sentinel and ledger", func(t *testing.T) {
		reset()
		db := sentinel(t)
		defer db.Close()
		opt := evidence(t, baseOpt, nil)
		opt.dryRun = true
		res := result{Phases: []string{"input_validated"}}
		if err := execute(context.Background(), opt, &res); err != nil {
			t.Fatal(err)
		}
		if strings.Join(res.Phases, ",") != "input_validated,preflight_passed,dry_run_complete" {
			t.Fatal("dry-run completion missing")
		}
		assertSentinel(t, db)
	})
	t.Run("user payment and money rows zero DDL", func(t *testing.T) {
		for _, fixture := range []string{"user", "payment", "money"} {
			t.Run(fixture, func(t *testing.T) {
				reset()
				db := sentinel(t)
				defer db.Close()
				_, err := db.Exec("INSERT INTO users(id,email,password_hash,role,status,provisioning_status,token_version,must_change_password,created_at,updated_at) VALUES('11111111111111111111111111111111','fixture@example.invalid','hash','user','active','ready',1,TRUE,UTC_TIMESTAMP(),UTC_TIMESTAMP())")
				if err != nil {
					t.Fatal(err)
				}
				if fixture == "payment" {
					_, err = db.Exec("INSERT INTO payment_orders(id,user_id,order_no,payment_channel,payment_method,amount,status,expire_at) VALUES('22222222222222222222222222222222','11111111111111111111111111111111','fixture-order','alipay_main','alipay',100,'pending',UTC_TIMESTAMP()+INTERVAL 1 DAY)")
				} else if fixture == "money" {
					_, err = db.Exec("INSERT INTO wallets(id,user_id,balance,freeze_balance,promo_balance,rebate_eligible_balance,recharge_frozen_balance,promo_frozen_balance) VALUES('33333333333333333333333333333333','11111111111111111111111111111111',1,0,0,1,0,0)")
				}
				if err != nil {
					t.Fatal(err)
				}
				opt := evidence(t, baseOpt, nil)
				snapshot, _, err := loadPreflight(context.Background(), db, opt)
				if err != nil {
					t.Fatal(err)
				}
				if fixture == "payment" && snapshotMetric(snapshot, "payment_orders").RowCount != 1 {
					t.Fatal("payment guard metric not exercised")
				}
				if fixture == "money" && snapshotMetric(snapshot, "wallet_balance").Amount == "0.0000" {
					t.Fatal("money guard metric not exercised")
				}
				res := result{}
				if execute(context.Background(), opt, &res) == nil {
					t.Fatal("unsafe rows accepted")
				}
				assertSentinel(t, db)
			})
		}
	})
	t.Run("success 34 migrations bootstrap postcheck", func(t *testing.T) {
		reset()
		adminCfg := *cfg
		adminCfg.DBName = ""
		admin, err := sql.Open("mysql", adminCfg.FormatDSN())
		if err != nil {
			t.Fatal(err)
		}
		defer admin.Close()
		neighbors := []string{cfg.DBName + "_local_backup", cfg.DBName + "_local_other"}
		for _, name := range neighbors {
			var exists int
			if err := admin.QueryRow("SELECT COUNT(*) FROM information_schema.schemata WHERE schema_name=?", name).Scan(&exists); err != nil || exists != 0 {
				t.Fatalf("neighbor %s must not preexist", name)
			}
			if _, err := admin.Exec("CREATE DATABASE `" + name + "`"); err != nil {
				t.Fatal(err)
			}
			name := name
			t.Cleanup(func() {
				cleanup, err := sql.Open("mysql", adminCfg.FormatDSN())
				if err != nil {
					t.Errorf("open neighbor cleanup: %v", err)
					return
				}
				defer cleanup.Close()
				if _, err := cleanup.Exec("DROP DATABASE `" + name + "`"); err != nil {
					t.Errorf("drop task-owned neighbor %s: %v", name, err)
				}
			})
			if _, err := admin.Exec("CREATE TABLE `" + name + "`.matrix_sentinel(id INT PRIMARY KEY)"); err != nil {
				t.Fatal(err)
			}
			if _, err := admin.Exec("INSERT INTO `" + name + "`.matrix_sentinel VALUES(52)"); err != nil {
				t.Fatal(err)
			}
		}
		db := sentinel(t)
		db.Close()
		opt := evidence(t, baseOpt, nil)
		res := result{}
		if err := execute(context.Background(), opt, &res); err != nil {
			t.Fatal(err)
		}
		if res.MigrationCount != 34 || res.FailurePhase != "" {
			t.Fatalf("result=%+v", res)
		}
		for _, name := range neighbors {
			var n int
			if err := admin.QueryRow("SELECT id FROM `" + name + "`.matrix_sentinel").Scan(&n); err != nil || n != 52 {
				t.Fatal("neighbor database changed")
			}
		}
		postDB, err := sql.Open("mysql", dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer postDB.Close()
		serviceDir, err := businessAPIRoot()
		if err != nil {
			t.Fatal(err)
		}
		migrationsDir := filepath.Join(serviceDir, migrationsPath)
		if _, err := postcheck(context.Background(), postDB, migrationsDir); err != nil {
			t.Fatal(err)
		}
		for _, role := range []string{"user", "admin"} {
			if _, err := postDB.Exec("INSERT INTO users(id,email,password_hash,role,status,provisioning_status,token_version,must_change_password,created_at,updated_at) VALUES('11111111111111111111111111111111','extra@example.invalid','hash',?,'active','ready',1,TRUE,UTC_TIMESTAMP(),UTC_TIMESTAMP())", role); err != nil {
				t.Fatal(err)
			}
			if _, err := postcheck(context.Background(), postDB, migrationsDir); err == nil {
				t.Fatalf("postcheck accepted extra %s", role)
			}
			if _, err := postDB.Exec("DELETE FROM users WHERE email='extra@example.invalid'"); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := postDB.Exec("UPDATE users SET role='user' WHERE role='admin'"); err != nil {
			t.Fatal(err)
		}
		if _, err := postcheck(context.Background(), postDB, migrationsDir); err == nil {
			t.Fatal("postcheck accepted zero active admins")
		}
	})
	t.Run("prelaunch authorized v4 zero DDL and exact target", func(t *testing.T) {
		originalGit := gitOutput
		gitOutput = func(name string, args ...string) (string, error) {
			if name == "git" && len(args) > 0 {
				switch args[0] {
				case "rev-parse":
					return authoritativeBaseSHA, nil
				case "status", "merge-base":
					return "", nil
				}
			}
			return originalGit(name, args...)
		}
		defer func() { gitOutput = originalGit }()
		rehearsalOpt := options{database: cfg.DBName, candidateSHA: authoritativeBaseSHA, confirmation: rehearsalConfirmation, target: "prelaunch-rehearsal", authorizationPath: "fixture-created-by-evidence-helper"}
		var disposableUUID string
		if err := admin.QueryRow("SELECT @@server_uuid").Scan(&disposableUUID); err != nil {
			t.Fatal(err)
		}
		t.Run("execution restricted to disposable target", func(t *testing.T) {
			if !disposableRehearsalTarget(cfg.DBName, cfg, disposableUUID) {
				t.Fatal("task-owned disposable target rejected")
			}
			for _, name := range []string{"unaapi", "new_api", "unaapi_batch5"} {
				if disposableRehearsalTarget(name, cfg, disposableUUID) {
					t.Fatalf("non-disposable database %s accepted", name)
				}
			}
			remote := *cfg
			remote.Addr = "business-mysql:3306"
			if disposableRehearsalTarget(cfg.DBName, &remote, disposableUUID) {
				t.Fatal("non-loopback MySQL accepted")
			}
			if disposableRehearsalTarget(cfg.DBName, cfg, "wrong-server-uuid") {
				t.Fatal("wrong server UUID accepted")
			}
		})
		// Use an approved table for the v4 sentinel: v4 refuses any extra table.
		sentinel := func(t *testing.T) *sql.DB {
			t.Helper()
			db, err := sql.Open("mysql", dsn)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec("INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES('feedfeedfeedfeedfeedfeedfeedfeed','sentinel@example.invalid','test-only','user','active','ready')"); err != nil {
				t.Fatal(err)
			}
			return db
		}
		assertSentinel := func(t *testing.T, db *sql.DB) {
			t.Helper()
			var count int
			if err := db.QueryRow("SELECT COUNT(*) FROM users WHERE id='feedfeedfeedfeedfeedfeedfeedfeed'").Scan(&count); err != nil || count != 1 {
				t.Fatal("v4 sentinel row changed")
			}
			if err := db.QueryRow("SELECT COUNT(*) FROM schema_migrations").Scan(&count); err != nil || count != 34 {
				t.Fatal("v4 migration ledger changed")
			}
		}
		t.Run("wrong fixed disposable UUID leaves target untouched", func(t *testing.T) {
			reset()
			db := sentinel(t)
			defer db.Close()
			if disposableRehearsalTarget(cfg.DBName, cfg, "wrong-server-uuid") {
				t.Fatal("wrong server UUID accepted")
			}
			assertSentinel(t, db)
		})
		adminCfg := *cfg
		adminCfg.DBName = ""
		admin, err := sql.Open("mysql", adminCfg.FormatDSN())
		if err != nil {
			t.Fatal(err)
		}
		defer admin.Close()
		neighbors := []string{cfg.DBName + "_rehearsal_backup", cfg.DBName + "_rehearsal_other"}
		for _, name := range neighbors {
			var exists int
			if err := admin.QueryRow("SELECT COUNT(*) FROM information_schema.schemata WHERE schema_name=?", name).Scan(&exists); err != nil || exists != 0 {
				t.Fatalf("neighbor %s must not preexist", name)
			}
			if _, err := admin.Exec("CREATE DATABASE `" + name + "`"); err != nil {
				t.Fatal(err)
			}
			name := name
			t.Cleanup(func() {
				cleanup, err := sql.Open("mysql", adminCfg.FormatDSN())
				if err != nil {
					t.Errorf("open rehearsal neighbor cleanup: %v", err)
					return
				}
				defer cleanup.Close()
				if _, err := cleanup.Exec("DROP DATABASE `" + name + "`"); err != nil {
					t.Errorf("drop task-owned rehearsal neighbor %s: %v", name, err)
				}
			})
			if _, err := admin.Exec("CREATE TABLE `" + name + "`.matrix_sentinel(id INT PRIMARY KEY)"); err != nil {
				t.Fatal(err)
			}
			if _, err := admin.Exec("INSERT INTO `" + name + "`.matrix_sentinel VALUES(53)"); err != nil {
				t.Fatal(err)
			}
		}
		assertNeighbors := func(t *testing.T) {
			t.Helper()
			for _, name := range neighbors {
				var id int
				if err := admin.QueryRow("SELECT id FROM `" + name + "`.matrix_sentinel").Scan(&id); err != nil || id != 53 {
					t.Fatalf("neighbor %s changed", name)
				}
			}
			var id, quota, usedQuota int
			if err := admin.QueryRow("SELECT id FROM new_api.matrix_sentinel").Scan(&id); err != nil || id != 53 {
				t.Fatal("new_api sentinel changed")
			}
			if err := admin.QueryRow("SELECT quota, used_quota FROM new_api.users WHERE id=1").Scan(&quota, &usedQuota); err != nil || quota != 100000000 || usedQuota != 0 {
				t.Fatal("new_api service admin changed")
			}
		}
		openFinalCheck := func(t *testing.T, opt options) (*sql.DB, *sql.Conn, string, int64, string, string) {
			t.Helper()
			db, err := sql.Open("mysql", dsn)
			if err != nil {
				t.Fatal(err)
			}
			db.SetMaxOpenConns(1)
			db.SetMaxIdleConns(1)
			var actualDB, uuid string
			var connectionID int64
			if err := db.QueryRow("SELECT DATABASE(), @@server_uuid, CONNECTION_ID()").Scan(&actualDB, &uuid, &connectionID); err != nil || actualDB != opt.database {
				db.Close()
				t.Fatalf("target identity: database=%s err=%v", actualDB, err)
			}
			snapshot, _, err := loadPreflight(context.Background(), db, opt)
			if err != nil {
				db.Close()
				t.Fatal(err)
			}
			evidenceSHA, err := fileSHA(opt.evidencePath)
			if err != nil {
				db.Close()
				t.Fatal(err)
			}
			adminConn, err := admin.Conn(context.Background())
			if err != nil {
				db.Close()
				t.Fatal(err)
			}
			return db, adminConn, uuid, connectionID, prelaunchreset.SnapshotHash(snapshot), evidenceSHA
		}
		t.Run("unknown targets rejected before DB", func(t *testing.T) {
			reset()
			db := sentinel(t)
			defer db.Close()
			for _, target := range []string{"production", "prod", "staging", "arbitrary", "prelaunch-rehearsal-copy"} {
				args := []string{"--database", cfg.DBName, "--candidate-sha", authoritativeBaseSHA, "--confirm", rehearsalConfirmation, "--target", target, "--evidence", "complete-evidence", "--audit-output", "complete-audit"}
				if _, err := parseOptions(args); err == nil {
					t.Fatalf("target %q accepted", target)
				}
			}
			assertSentinel(t, db)
			assertNeighbors(t)
		})
		t.Run("direct execute input gates", func(t *testing.T) {
			for _, target := range []string{"production", "prod", "staging", "arbitrary", "prelaunch-rehearsal-copy"} {
				t.Run(target, func(t *testing.T) {
					reset()
					db := sentinel(t)
					db.Close()
					opt := evidence(t, rehearsalOpt, nil)
					opt.target = target
					res := result{}
					if execute(context.Background(), opt, &res) == nil || res.FailurePhase != "preflight" {
						t.Fatalf("direct execute accepted target %q: %+v", target, res)
					}
					db, err := sql.Open("mysql", dsn)
					if err != nil {
						t.Fatal(err)
					}
					defer db.Close()
					assertSentinel(t, db)
					assertNeighbors(t)
				})
			}
			t.Run("dirty override", func(t *testing.T) {
				reset()
				db := sentinel(t)
				db.Close()
				opt := evidence(t, rehearsalOpt, nil)
				opt.allowDirtyLocal = true
				res := result{}
				if execute(context.Background(), opt, &res) == nil || res.FailurePhase != "preflight" {
					t.Fatalf("direct execute accepted rehearsal dirty override: %+v", res)
				}
				db, err := sql.Open("mysql", dsn)
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				assertSentinel(t, db)
				assertNeighbors(t)
			})
		})
		t.Run("base not ancestor", func(t *testing.T) {
			reset()
			db := sentinel(t)
			db.Close()
			opt := evidence(t, rehearsalOpt, nil)
			workingGit := gitOutput
			gitOutput = func(name string, args ...string) (string, error) {
				if name == "git" && len(args) > 0 && args[0] == "merge-base" {
					return "", errors.New("not ancestor")
				}
				return workingGit(name, args...)
			}
			res := result{}
			err := execute(context.Background(), opt, &res)
			gitOutput = workingGit
			if err == nil || res.FailurePhase != "preflight" {
				t.Fatalf("non-ancestor base did not fail preflight: %+v", res)
			}
			db, err = sql.Open("mysql", dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			assertSentinel(t, db)
			assertNeighbors(t)
		})
		refusals := map[string]func(*prelaunchreset.Evidence){
			"missing quiescence":               func(e *prelaunchreset.Evidence) { e.Quiescence = nil },
			"stale quiescence":                 func(e *prelaunchreset.Evidence) { e.Quiescence.ObservedAt = time.Now().UTC().Add(-time.Hour) },
			"wrong target":                     func(e *prelaunchreset.Evidence) { e.Target = "staging" },
			"wrong base":                       func(e *prelaunchreset.Evidence) { e.AuthoritativeMainSHA = strings.Repeat("0", 40) },
			"wrong candidate":                  func(e *prelaunchreset.Evidence) { e.CandidateSHA = strings.Repeat("0", 40) },
			"wrong UUID":                       func(e *prelaunchreset.Evidence) { e.EnvironmentIdentity = "wrong" },
			"wrong snapshot":                   func(e *prelaunchreset.Evidence) { e.SnapshotSHA256 = strings.Repeat("0", 64) },
			"business api active":              func(e *prelaunchreset.Evidence) { *e.Quiescence.Components[0].ActiveReplicas = 1 },
			"settlement active":                func(e *prelaunchreset.Evidence) { *e.Quiescence.Components[1].ActiveReplicas = 1 },
			"outbox active":                    func(e *prelaunchreset.Evidence) { *e.Quiescence.Components[2].ActiveReplicas = 1 },
			"billing active":                   func(e *prelaunchreset.Evidence) { *e.Quiescence.Components[3].ActiveReplicas = 1 },
			"payment writer active":            func(e *prelaunchreset.Evidence) { *e.Quiescence.Components[4].ActiveReplicas = 1 },
			"outflow active":                   func(e *prelaunchreset.Evidence) { *e.Quiescence.Components[5].ActiveReplicas = 1 },
			"deployment active":                func(e *prelaunchreset.Evidence) { *e.Quiescence.Components[6].ActiveReplicas = 1 },
			"ingress active":                   func(e *prelaunchreset.Evidence) { *e.Quiescence.Components[7].ActiveReplicas = 1 },
			"payment capability active":        func(e *prelaunchreset.Evidence) { *e.Quiescence.Components[8].ActiveReplicas = 1 },
			"destruction authorization absent": func(e *prelaunchreset.Evidence) { e.Authorization.DataDestructionApproved = nil },
			"destruction scope mismatch":       func(e *prelaunchreset.Evidence) { e.Authorization.DestroyDatabase = "other" },
			"funds obligation uncleared":       func(e *prelaunchreset.Evidence) { e.Authorization.FundsObligationsCleared = boolValue(false) },
			"retention plan absent":            func(e *prelaunchreset.Evidence) { e.Authorization.RequiredRetentionPlanApproved = boolValue(false) },
			"cross service incomplete":         func(e *prelaunchreset.Evidence) { e.Authorization.CrossServiceDispositionComplete = boolValue(false) },
			"real payment":                     func(e *prelaunchreset.Evidence) { e.RealPaymentsEverReceived = boolValue(true) },
			"real recharge":                    func(e *prelaunchreset.Evidence) { e.RealRechargesEverCredited = boolValue(true) },
			"real funds":                       func(e *prelaunchreset.Evidence) { e.RealFundsEverHeld = boolValue(true) },
			"public ingress true":              func(e *prelaunchreset.Evidence) { e.PublicIngressEnabled = boolValue(true) },
			"payment capability true":          func(e *prelaunchreset.Evidence) { e.PaymentCapabilityEnabled = boolValue(true) },
		}
		for name, mutate := range refusals {
			t.Run(name, func(t *testing.T) {
				reset()
				db := sentinel(t)
				db.Close()
				opt := evidence(t, rehearsalOpt, mutate)
				res := result{}
				if execute(context.Background(), opt, &res) == nil || res.FailurePhase != "preflight" {
					t.Fatalf("unsafe rehearsal evidence did not fail preflight: %+v", res)
				}
				db, err := sql.Open("mysql", dsn)
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				assertSentinel(t, db)
				assertNeighbors(t)
			})
		}
		t.Run("new_api token blocks before DDL", func(t *testing.T) {
			reset()
			db := sentinel(t)
			defer db.Close()
			if _, err := admin.Exec("INSERT INTO new_api.tokens VALUES(53)"); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if _, err := admin.Exec("DELETE FROM new_api.tokens WHERE id=53"); err != nil {
					t.Error(err)
				}
			}()
			opt := evidence(t, rehearsalOpt, nil)
			res := result{}
			if execute(context.Background(), opt, &res) == nil || res.FailurePhase != "preflight" {
				t.Fatalf("new_api token did not block: %+v", res)
			}
			assertSentinel(t, db)
			assertNeighbors(t)
		})
		t.Run("current schema unexpected table blocks before DDL", func(t *testing.T) {
			reset()
			db := sentinel(t)
			defer db.Close()
			opt := evidence(t, rehearsalOpt, nil)
			if _, err := db.Exec("CREATE TABLE unexpected_table(id INT PRIMARY KEY)"); err != nil {
				t.Fatal(err)
			}
			res := result{}
			if execute(context.Background(), opt, &res) == nil || res.FailurePhase != "preflight" {
				t.Fatalf("unexpected table did not block: %+v", res)
			}
			assertSentinel(t, db)
			var count int
			if err := db.QueryRow("SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='unexpected_table'").Scan(&count); err != nil || count != 1 {
				t.Fatal("unexpected table was modified")
			}
			assertNeighbors(t)
		})
		t.Run("current schema unexpected view blocks before DDL", func(t *testing.T) {
			reset()
			db := sentinel(t)
			defer db.Close()
			opt := evidence(t, rehearsalOpt, nil)
			if _, err := db.Exec("CREATE VIEW unexpected_view AS SELECT id FROM users"); err != nil {
				t.Fatal(err)
			}
			res := result{}
			if execute(context.Background(), opt, &res) == nil || res.FailurePhase != "preflight" {
				t.Fatalf("unexpected view did not block: %+v", res)
			}
			assertSentinel(t, db)
			assertNeighbors(t)
		})
		for name, ddl := range map[string]string{
			"extra column":     "ALTER TABLE users ADD COLUMN unexpected_column INT NULL",
			"extra index":      "CREATE INDEX unexpected_index ON users(status)",
			"extra constraint": "ALTER TABLE users ADD CONSTRAINT unexpected_check CHECK (LENGTH(email)>0)",
		} {
			t.Run("current schema "+name+" zero DDL", func(t *testing.T) {
				reset()
				db := sentinel(t)
				defer db.Close()
				opt := evidence(t, rehearsalOpt, nil)
				if _, err := db.Exec(ddl); err != nil {
					t.Fatal(err)
				}
				res := result{}
				if execute(context.Background(), opt, &res) == nil || res.FailurePhase != "preflight" {
					t.Fatalf("structural drift accepted: %+v", res)
				}
				assertSentinel(t, db)
				assertNeighbors(t)
			})
		}
		t.Run("missing evidence", func(t *testing.T) {
			reset()
			db := sentinel(t)
			db.Close()
			opt := rehearsalOpt
			opt.evidencePath = filepath.Join(root, "missing-rehearsal-evidence")
			opt.auditOutput = filepath.Join(root, "missing-rehearsal-audit")
			res := result{}
			if execute(context.Background(), opt, &res) == nil || res.FailurePhase != "preflight" {
				t.Fatalf("missing evidence did not fail preflight: %+v", res)
			}
			db, err := sql.Open("mysql", dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			assertSentinel(t, db)
			assertNeighbors(t)
		})
		t.Run("dry run", func(t *testing.T) {
			reset()
			db := sentinel(t)
			defer db.Close()
			if _, err := db.Exec("INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES('53535353535353535353535353535353','historical-customer@example.invalid','test-only','user','active','ready')"); err != nil {
				t.Fatal(err)
			}
			opt := evidence(t, rehearsalOpt, func(e *prelaunchreset.Evidence) {
				e.RealUsersEverExisted = boolValue(true)
				e.PublicTrafficEverServed = boolValue(true)
			})
			opt.dryRun = true
			res := result{Phases: []string{"input_validated"}}
			if err := execute(context.Background(), opt, &res); err != nil {
				t.Fatal(err)
			}
			assertSentinel(t, db)
			assertNeighbors(t)
		})
		t.Run("active DB session final barrier", func(t *testing.T) {
			reset()
			db := sentinel(t)
			defer db.Close()
			opt := evidence(t, rehearsalOpt, nil)
			res := result{}
			if execute(context.Background(), opt, &res) == nil || res.FailurePhase != "recreate" {
				t.Fatalf("active target session passed final barrier: %+v", res)
			}
			assertSentinel(t, db)
			assertNeighbors(t)
		})
		t.Run("evidence mutation after preflight zero DDL", func(t *testing.T) {
			reset()
			db := sentinel(t)
			defer db.Close()
			opt := evidence(t, rehearsalOpt, nil)
			target, adminConn, uuid, connectionID, snapshotSHA, evidenceSHA := openFinalCheck(t, opt)
			defer target.Close()
			defer adminConn.Close()
			file, err := os.OpenFile(opt.evidencePath, os.O_APPEND|os.O_WRONLY, 0600)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = file.WriteString("\n"); err != nil {
				file.Close()
				t.Fatal(err)
			}
			if err = file.Close(); err != nil {
				t.Fatal(err)
			}
			err = finalRehearsalCheck(context.Background(), target, adminConn, opt, uuid, connectionID, snapshotSHA, evidenceSHA)
			if err == nil || !strings.Contains(err.Error(), "snapshot or evidence changed before DDL") {
				t.Fatalf("changed evidence passed final barrier: %v", err)
			}
			assertSentinel(t, db)
			assertNeighbors(t)
		})
		t.Run("snapshot mutation after preflight zero DDL", func(t *testing.T) {
			reset()
			db := sentinel(t)
			defer db.Close()
			opt := evidence(t, rehearsalOpt, nil)
			target, adminConn, uuid, connectionID, snapshotSHA, evidenceSHA := openFinalCheck(t, opt)
			defer target.Close()
			defer adminConn.Close()
			const userID = "53535353535353535353535353535353"
			if _, err := db.Exec("INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?, 'snapshot-change@example.invalid', 'test-only', 'user', 'active', 'ready')", userID); err != nil {
				t.Fatal(err)
			}
			err := finalRehearsalCheck(context.Background(), target, adminConn, opt, uuid, connectionID, snapshotSHA, evidenceSHA)
			if err == nil || !strings.Contains(err.Error(), "snapshot or evidence changed before DDL") {
				t.Fatalf("changed snapshot passed final barrier: %v", err)
			}
			var users int
			if err := db.QueryRow("SELECT COUNT(*) FROM users WHERE id=?", userID).Scan(&users); err != nil || users != 1 {
				t.Fatal("snapshot mutation disappeared")
			}
			assertSentinel(t, db)
			assertNeighbors(t)
		})
		t.Run("pending metadata lock final barrier zero DDL", func(t *testing.T) {
			reset()
			db := sentinel(t)
			opt := evidence(t, rehearsalOpt, nil)
			target, adminConn, uuid, connectionID, snapshotSHA, evidenceSHA := openFinalCheck(t, opt)
			defer target.Close()
			defer adminConn.Close()
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}

			holder, err := admin.Conn(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			defer holder.Close()
			tx, err := holder.BeginTx(context.Background(), nil)
			if err != nil {
				t.Fatal(err)
			}
			var sentinelID string
			if err := tx.QueryRow("SELECT id FROM `" + cfg.DBName + "`.users WHERE id='feedfeedfeedfeedfeedfeedfeedfeed'").Scan(&sentinelID); err != nil || sentinelID != "feedfeedfeedfeedfeedfeedfeedfeed" {
				t.Fatalf("hold metadata lock: id=%s err=%v", sentinelID, err)
			}
			alterCtx, cancelAlter := context.WithCancel(context.Background())
			alterDone := make(chan error, 1)
			go func() {
				_, alterErr := admin.ExecContext(alterCtx, "ALTER TABLE `"+cfg.DBName+"`.users ADD COLUMN blocked INT NULL")
				alterDone <- alterErr
			}()
			alterFinished := false
			defer func() {
				cancelAlter()
				if !alterFinished {
					select {
					case <-alterDone:
					case <-time.After(5 * time.Second):
					}
				}
				_ = tx.Rollback()
			}()
			deadline := time.Now().Add(5 * time.Second)
			for {
				var pending int
				if err := admin.QueryRow("SELECT COUNT(*) FROM performance_schema.metadata_locks WHERE OBJECT_SCHEMA=? AND OBJECT_NAME='users' AND LOCK_STATUS='PENDING'", cfg.DBName).Scan(&pending); err != nil {
					t.Fatal(err)
				}
				if pending > 0 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("pending metadata lock did not appear")
				}
				time.Sleep(10 * time.Millisecond)
			}
			err = finalRehearsalCheck(context.Background(), target, adminConn, opt, uuid, connectionID, snapshotSHA, evidenceSHA)
			if err == nil || !strings.Contains(err.Error(), "metadata locks are not drained") {
				t.Fatalf("pending metadata lock passed final barrier: %v", err)
			}
			cancelAlter()
			select {
			case <-alterDone:
				alterFinished = true
			case <-time.After(5 * time.Second):
				t.Fatal("cancel pending metadata DDL")
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			// The induced ALTER is an independent test writer; cancellation can race its server-side completion.
			db, err = sql.Open("mysql", dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			assertSentinel(t, db)
			assertNeighbors(t)
		})
		t.Run("positive exact target", func(t *testing.T) {
			reset()
			db := sentinel(t)
			if _, err := db.Exec("INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES('53535353535353535353535353535353','historical-customer@example.invalid','test-only','user','active','ready')"); err != nil {
				t.Fatal(err)
			}
			db.Close()
			opt := evidence(t, rehearsalOpt, func(e *prelaunchreset.Evidence) {
				e.RealUsersEverExisted = boolValue(true)
				e.PublicTrafficEverServed = boolValue(true)
			})
			res := result{}
			if err := execute(context.Background(), opt, &res); err != nil {
				t.Fatal(err)
			}
			if res.MigrationCount != 34 || !containsPhase(res.Phases, "final_pre_ddl_recheck_passed") || !containsPhase(res.Phases, "postcheck_passed") {
				t.Fatalf("incomplete rehearsal result: %+v", res)
			}
			assertNeighbors(t)
			postDB, err := sql.Open("mysql", dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer postDB.Close()
			serviceDir, _ := businessAPIRoot()
			if _, err := postcheck(context.Background(), postDB, filepath.Join(serviceDir, migrationsPath)); err != nil {
				t.Fatal(err)
			}
		})
		t.Run("legacy 0023 customer history to current migrations", func(t *testing.T) {
			adminCfg := *cfg
			adminCfg.DBName = ""
			admin, err := sql.Open("mysql", adminCfg.FormatDSN())
			if err != nil {
				t.Fatal(err)
			}
			defer admin.Close()
			quoted := "`" + cfg.DBName + "`"
			if _, err := admin.Exec("DROP DATABASE IF EXISTS " + quoted); err != nil {
				t.Fatal(err)
			}
			if _, err := admin.Exec("CREATE DATABASE " + quoted + " CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci"); err != nil {
				t.Fatal(err)
			}
			serviceDir, err := businessAPIRoot()
			if err != nil {
				t.Fatal(err)
			}
			names, err := migrationNames(filepath.Join(serviceDir, migrationsPath))
			if err != nil || len(names) != 34 {
				t.Fatalf("migration names: %v", err)
			}
			legacyDir := filepath.Join(root, "legacy-0023-migrations")
			if err := os.Mkdir(legacyDir, 0700); err != nil {
				t.Fatal(err)
			}
			for _, name := range names[:25] {
				raw, err := os.ReadFile(filepath.Join(serviceDir, migrationsPath, name))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(legacyDir, name), raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := runOwner("legacy migrate", "go", "run", "./cmd/migrate", "--dir", legacyDir); err != nil {
				t.Fatal(err)
			}
			fingerprintDB, err := sql.Open("mysql", dsn)
			if err != nil {
				t.Fatal(err)
			}
			tx, err := fingerprintDB.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
			if err != nil {
				t.Fatal(err)
			}
			fingerprint, err := structuralInventorySHA(context.Background(), tx)
			_ = tx.Rollback()
			_ = fingerprintDB.Close()
			if err != nil {
				t.Fatal(err)
			}
			t.Log("legacy-0023 structural SHA-256:", fingerprint)
			if fingerprint != legacyStructuralSHA {
				t.Fatal("legacy migration structural manifest drift")
			}
			db, err := sql.Open("mysql", dsn)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec("CREATE TABLE unexpected_legacy_table(id INT PRIMARY KEY)"); err != nil {
				t.Fatal(err)
			}
			if _, _, err := loadPreflight(context.Background(), db, rehearsalOpt); err == nil {
				t.Fatal("mixed legacy schema accepted")
			}
			if _, err := db.Exec("DROP TABLE unexpected_legacy_table"); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec("INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES('53535353535353535353535353535353','historical-customer@example.invalid','test-only','user','active','ready')"); err != nil {
				t.Fatal(err)
			}
			opt := evidence(t, rehearsalOpt, func(e *prelaunchreset.Evidence) { e.RealUsersEverExisted = boolValue(true) })
			snapshot, _, err := loadPreflight(context.Background(), db, opt)
			if err != nil || snapshot.SourceSchema != "legacy-0023" {
				t.Fatalf("legacy snapshot: %s %v", snapshot.SourceSchema, err)
			}
			opt.dryRun = true
			res := result{Phases: []string{"input_validated"}}
			if err := execute(context.Background(), opt, &res); err != nil {
				t.Fatal(err)
			}
			var migrationCount int
			if err := db.QueryRow("SELECT COUNT(*) FROM schema_migrations").Scan(&migrationCount); err != nil || migrationCount != 25 {
				t.Fatalf("dry-run changed legacy schema: %d %v", migrationCount, err)
			}
			db.Close()
			opt = evidence(t, rehearsalOpt, func(e *prelaunchreset.Evidence) { e.RealUsersEverExisted = boolValue(true) })
			opt.auditOutput = filepath.Join(root, "legacy-0023-execute-audit.json")
			res = result{Phases: []string{"input_validated"}}
			if err := execute(context.Background(), opt, &res); err != nil {
				t.Fatal(err)
			}
			if res.MigrationCount != 34 || !containsPhase(res.Phases, "postcheck_passed") {
				t.Fatalf("legacy rebuild incomplete: %+v", res)
			}
			assertNeighbors(t)
		})
	})
	t.Run("phase failures stop", func(t *testing.T) {
		originalOwner, originalPost := ownerRunner, postchecker
		defer func() { ownerRunner = originalOwner; postchecker = originalPost }()
		t.Run("migration", func(t *testing.T) {
			reset()
			opt := evidence(t, baseOpt, nil)
			ownerRunner = func(name, command string, args ...string) error { return errors.New("induced migration failure") }
			res := result{}
			if execute(context.Background(), opt, &res) == nil || res.FailurePhase != "migrate" {
				t.Fatalf("result=%+v", res)
			}
		})
		t.Run("bootstrap", func(t *testing.T) {
			reset()
			opt := evidence(t, baseOpt, nil)
			ownerRunner = func(name, command string, args ...string) error {
				if name == "admin bootstrap" {
					return errors.New("induced bootstrap failure")
				}
				return runOwner(name, command, args...)
			}
			res := result{}
			if execute(context.Background(), opt, &res) == nil || res.FailurePhase != "bootstrap" {
				t.Fatalf("result=%+v", res)
			}
		})
		t.Run("postcheck", func(t *testing.T) {
			reset()
			opt := evidence(t, baseOpt, nil)
			ownerRunner = runOwner
			postchecker = func(context.Context, *sql.DB, string) (int, error) {
				return 34, errors.New("induced postcheck failure")
			}
			res := result{}
			if execute(context.Background(), opt, &res) == nil || res.FailurePhase != "postcheck" {
				t.Fatalf("result=%+v", res)
			}
		})
	})
}

func boolValue(value bool) *bool { return &value }

func int64Value(value int64) *int64 { return &value }

func ensureQuiescence(current *prelaunchreset.Quiescence, evidence prelaunchreset.Evidence, now time.Time) *prelaunchreset.Quiescence {
	if current != nil {
		return current
	}
	return &prelaunchreset.Quiescence{ObservedAt: now.Add(-time.Minute), ExpiresAt: now.Add(20 * time.Minute), Target: evidence.Target, DatabaseName: evidence.DatabaseName, CandidateSHA: evidence.CandidateSHA, AuthoritativeMainSHA: evidence.AuthoritativeMainSHA, EnvironmentIdentity: evidence.EnvironmentIdentity, SnapshotSHA256: evidence.SnapshotSHA256, DeploymentLockActive: boolValue(true), TargetDBSessionsDrained: boolValue(true)}
}

func containsPhase(phases []string, want string) bool {
	for _, phase := range phases {
		if phase == want {
			return true
		}
	}
	return false
}

func snapshotMetric(snapshot prelaunchreset.Snapshot, name string) prelaunchreset.Metric {
	for _, metric := range snapshot.Metrics {
		if metric.Name == name {
			return metric
		}
	}
	return prelaunchreset.Metric{}
}
