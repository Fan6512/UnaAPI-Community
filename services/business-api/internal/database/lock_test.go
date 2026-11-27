package database

import "testing"

func TestForUpdateSuffix(t *testing.T) {
	if got := QueryForUpdate("SELECT id FROM wallets", DialectMySQL); got != "SELECT id FROM wallets FOR UPDATE" {
		t.Fatal(got)
	}
	if got := QueryForUpdate("SELECT id FROM wallets", DialectSQLite); got != "SELECT id FROM wallets" {
		t.Fatal(got)
	}
}
