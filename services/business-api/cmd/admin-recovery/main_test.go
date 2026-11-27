package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadInputRejectsUnsafeRecoveryInputs(t *testing.T) {
	directory := t.TempDir()
	email := writeRecoveryInput(t, directory, "email", "Admin@UnaAPI.com\n")
	password := writeRecoveryInput(t, directory, "password", "1234567890123456\n")
	confirmation := writeRecoveryInput(t, directory, "confirmation", confirmationPrefix+"admin@unaapi.com\n")
	reason := writeRecoveryInput(t, directory, "reason", "管理员离线恢复\n")

	t.Run("missing input file", func(t *testing.T) {
		_, err := readInput(email, password, confirmation, filepath.Join(directory, "missing"))
		if err == nil {
			t.Fatal("missing recovery input must be rejected")
		}
	})

	t.Run("confirmation mismatch", func(t *testing.T) {
		wrongConfirmation := writeRecoveryInput(t, directory, "wrong-confirmation", confirmationPrefix+"other@unaapi.com\n")
		_, err := readInput(email, password, wrongConfirmation, reason)
		if err == nil {
			t.Fatal("mismatched confirmation must be rejected")
		}
	})

	t.Run("short password", func(t *testing.T) {
		shortPassword := writeRecoveryInput(t, directory, "short-password", "too-short\n")
		_, err := readInput(email, shortPassword, confirmation, reason)
		if err == nil {
			t.Fatal("short password must be rejected")
		}
	})

	t.Run("invalid reason", func(t *testing.T) {
		invalidReason := writeRecoveryInput(t, directory, "invalid-reason", "x\n")
		_, err := readInput(email, password, confirmation, invalidReason)
		if err == nil {
			t.Fatal("invalid reason must be rejected")
		}
	})
}

func TestReadInputNormalizesEmailAndKeepsPasswordOutOfErrors(t *testing.T) {
	directory := t.TempDir()
	passwordValue := "unprintable-admin-password"
	email := writeRecoveryInput(t, directory, "email", " ADMIN@UnaAPI.com \n")
	password := writeRecoveryInput(t, directory, "password", passwordValue+"\n")
	confirmation := writeRecoveryInput(t, directory, "confirmation", confirmationPrefix+"admin@unaapi.com\n")
	reason := writeRecoveryInput(t, directory, "reason", "管理员离线恢复\n")

	input, err := readInput(email, password, confirmation, reason)
	if err != nil {
		t.Fatalf("read valid recovery input: %v", err)
	}
	defer clear(input.password)
	if input.email != "admin@unaapi.com" {
		t.Fatalf("normalized email = %q", input.email)
	}
	if string(input.password) != passwordValue {
		t.Fatal("password input was not preserved for bcrypt")
	}
}

func writeRecoveryInput(t *testing.T, directory, name, content string) string {
	t.Helper()
	path := filepath.Join(directory, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
