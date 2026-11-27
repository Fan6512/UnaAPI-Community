package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/prelaunchreset"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	flags := flag.NewFlagSet("prelaunch-reset-guard", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	target := flags.String("target", "", "目标环境的稳定名称")
	evidencePath := flags.String("evidence", "", "运营证据 JSON；缺失时 guard 必定拒绝")
	sqlPath := flags.String("sql", "migrations/verification/0030_prelaunch_empty_reset_guard.sql", "只读核验 SQL")
	maxAge := flags.Duration("max-age", 30*time.Minute, "运营证据最大有效时间")
	if err := flags.Parse(args); err != nil {
		return 1
	}
	if strings.TrimSpace(*target) == "" || *maxAge <= 0 {
		fmt.Fprintln(os.Stderr, "--target is required and --max-age must be positive")
		return 1
	}
	if *maxAge > prelaunchreset.MaxEvidenceAge {
		fmt.Fprintln(os.Stderr, "--max-age cannot exceed 30m")
		return 1
	}
	dsn := strings.TrimSpace(os.Getenv("MYSQL_DSN"))
	if dsn == "" {
		fmt.Fprintln(os.Stderr, "MYSQL_DSN is required")
		return 1
	}
	rawSQL, err := os.ReadFile(*sqlPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "read guard SQL")
		return 1
	}
	if err := prelaunchreset.ValidateReadOnlySQL(string(rawSQL)); err != nil {
		fmt.Fprintln(os.Stderr, "guard SQL is not one read-only SELECT")
		return 1
	}
	evidence := prelaunchreset.Evidence{}
	if strings.TrimSpace(*evidencePath) != "" {
		raw, readErr := os.ReadFile(*evidencePath)
		if readErr != nil {
			fmt.Fprintln(os.Stderr, "read operational evidence")
			return 1
		}
		if decodeErr := json.Unmarshal(raw, &evidence); decodeErr != nil {
			fmt.Fprintln(os.Stderr, "decode operational evidence")
			return 1
		}
	}

	db, err := sql.Open("mysql", dsn)
	if err != nil {
		fmt.Fprintln(os.Stderr, "open MySQL")
		return 1
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted, ReadOnly: true})
	if err != nil {
		fmt.Fprintln(os.Stderr, "begin read-only guard")
		return 1
	}
	defer tx.Rollback()
	var databaseName, environmentIdentity string
	if err := tx.QueryRowContext(ctx, "SELECT DATABASE(), @@server_uuid").Scan(&databaseName, &environmentIdentity); err != nil {
		fmt.Fprintln(os.Stderr, "read MySQL identity")
		return 1
	}
	rows, err := tx.QueryContext(ctx, string(rawSQL))
	if err != nil {
		fmt.Fprintln(os.Stderr, "execute guard aggregates")
		return 1
	}
	defer rows.Close()
	snapshot := prelaunchreset.Snapshot{Target: strings.TrimSpace(*target), DatabaseName: databaseName}
	for rows.Next() {
		var metric prelaunchreset.Metric
		if err := rows.Scan(&metric.Name, &metric.RowCount, &metric.Amount, &metric.Unit); err != nil {
			fmt.Fprintln(os.Stderr, "scan guard aggregates")
			return 1
		}
		snapshot.Metrics = append(snapshot.Metrics, metric)
	}
	if err := rows.Err(); err != nil {
		fmt.Fprintln(os.Stderr, "read guard aggregates")
		return 1
	}
	report := prelaunchreset.Evaluate(snapshot, evidence, time.Now().UTC(), *maxAge)
	result := struct {
		prelaunchreset.Report
		EnvironmentIdentity string                  `json:"environment_identity"`
		Metrics             []prelaunchreset.Metric `json:"metrics"`
	}{Report: report, EnvironmentIdentity: environmentIdentity, Metrics: snapshot.Metrics}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(result); err != nil {
		fmt.Fprintln(os.Stderr, "encode guard report")
		return 1
	}
	if report.Decision != "eligible_for_manual_reset_review" {
		return 2
	}
	return 0
}
