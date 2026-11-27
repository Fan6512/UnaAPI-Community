package main

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestParseOptionsFailClosed(t *testing.T) {
	base := []string{"--database", "unaapi_disposable", "--candidate-sha", implementationBaseSHA, "--confirm", confirmationPhrase, "--target", "local-disposable", "--evidence", "evidence.json", "--audit-output", "audit.json"}
	if _, err := parseOptions(base); err != nil {
		t.Fatal(err)
	}
	rehearsal := []string{"--database", "unaapi_disposable", "--candidate-sha", authoritativeBaseSHA, "--confirm", rehearsalConfirmation, "--target", "prelaunch-rehearsal", "--evidence", "evidence.json", "--audit-output", "audit.json", "--authorization", "grant.json"}
	if _, err := parseOptions(rehearsal); err != nil {
		t.Fatal(err)
	}
	bad := [][]string{
		{"--database", "unaapi_*", "--candidate-sha", implementationBaseSHA, "--confirm", confirmationPhrase, "--target", "local-disposable", "--evidence", "x", "--audit-output", "x"},
		{"--database", "unaapi", "--candidate-sha", strings.Repeat("0", 39), "--confirm", confirmationPhrase, "--target", "local-disposable", "--evidence", "x", "--audit-output", "x"},
		{"--database", "unaapi", "--candidate-sha", implementationBaseSHA, "--confirm", "wrong", "--target", "local-disposable", "--evidence", "x", "--audit-output", "x"},
		{"--database", "unaapi", "--candidate-sha", implementationBaseSHA, "--confirm", confirmationPhrase, "--target", "production", "--evidence", "x", "--audit-output", "x"},
	}
	for _, target := range []string{"", "production", "prod", "staging", "prelaunch", "prelaunch-rehearsal-copy", "arbitrary"} {
		bad = append(bad, []string{"--database", "unaapi", "--candidate-sha", authoritativeBaseSHA, "--confirm", rehearsalConfirmation, "--target", target, "--evidence", "x", "--audit-output", "x"})
	}
	bad = append(bad,
		[]string{"--database", "unaapi", "--candidate-sha", authoritativeBaseSHA, "--confirm", confirmationPhrase, "--target", "prelaunch-rehearsal", "--evidence", "x", "--audit-output", "x"},
		[]string{"--database", "unaapi", "--candidate-sha", authoritativeBaseSHA, "--confirm", rehearsalConfirmation, "--target", "prelaunch-rehearsal", "--evidence", "x", "--audit-output", "x", "--allow-dirty-local-disposable"},
	)
	for _, args := range bad {
		if _, err := parseOptions(args); err == nil {
			t.Fatalf("accepted unsafe args %v", args)
		}
	}
}

func TestMigrationNamesUseFullSortedFilenames(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"0015_b.sql", "0014_b.sql", "0015_a.sql", "0014_a.sql", "ignore.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("SELECT 1;"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	names, err := migrationNames(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := "0014_a.sql,0014_b.sql,0015_a.sql,0015_b.sql"
	if strings.Join(names, ",") != want {
		t.Fatalf("names=%v want=%s", names, want)
	}
}

func TestAuditOutputExclusiveOutsideWorktree(t *testing.T) {
	repo, err := commandOutput("git", "rev-parse", "--show-toplevel")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	evidence := filepath.Join(root, "evidence.json")
	if err := os.WriteFile(evidence, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "audit.json")
	for name, path := range map[string]string{
		"worktree":       filepath.Join(repo, "never-create-audit.json"),
		"evidence":       evidence,
		"missing parent": filepath.Join(root, "absent", "audit.json"),
	} {
		t.Run(name, func(t *testing.T) {
			if file, err := claimAudit(options{auditOutput: path, evidencePath: evidence}); err == nil {
				file.Close()
				t.Fatal("unsafe audit output accepted")
			}
		})
	}
	if err := os.WriteFile(outside, []byte("sentinel"), 0600); err != nil {
		t.Fatal(err)
	}
	if file, err := claimAudit(options{auditOutput: outside, evidencePath: evidence}); err == nil {
		file.Close()
		t.Fatal("existing audit overwritten")
	}
	if raw, err := os.ReadFile(outside); err != nil || string(raw) != "sentinel" {
		t.Fatal("existing audit changed")
	}
	if err := os.Remove(outside); err != nil {
		t.Fatal(err)
	}
	file, err := claimAudit(options{auditOutput: outside, evidencePath: evidence})
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := writeAudit(file, result{Status: "first"}); err != nil {
		t.Fatal(err)
	}
	if err := writeAudit(file, result{Status: "second"}); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(outside); err != nil || !strings.Contains(string(raw), `"status": "second"`) || strings.Contains(string(raw), `"status": "first"`) {
		t.Fatal("claimed audit file was not updated in place")
	}
	if raw, err := os.ReadFile(evidence); err != nil || string(raw) != "keep" {
		t.Fatal("evidence input changed")
	}
	link := filepath.Join(root, "repo-link")
	if err := os.Symlink(repo, link); err == nil {
		if file, err := claimAudit(options{auditOutput: filepath.Join(link, "audit.json"), evidencePath: evidence}); err == nil {
			file.Close()
			t.Fatal("reparse parent into worktree accepted")
		}
	}
}

func TestCurrentTablesSortedIncludesRechargeCodes(t *testing.T) {
	tables := strings.Fields(currentTables)
	if !sort.StringsAreSorted(tables) {
		t.Fatal("current table metadata must match ORDER BY table_name")
	}
	found := false
	for _, table := range tables {
		if table == "recharge_codes" {
			found = true
		}
	}
	if !found {
		t.Fatal("recharge_codes missing from current schema inventory")
	}
	names, err := migrationNames(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	if len(names) < 6 || strings.Join(names[len(names)-6:], ",") != "0036_persistent_recharge_code.sql,0037_image_contract_pending.sql,0038_image_billing_snapshot.sql,0039_request_price_identity.sql,0040_image_api_reservations.sql,0041_image_api_commercial_contract.sql" {
		t.Fatal("new migration missing from current source inventory")
	}
}
