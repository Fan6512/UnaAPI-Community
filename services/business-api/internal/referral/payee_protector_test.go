package referral

import (
	"encoding/base64"
	"os"
	"strings"
	"testing"
)

func TestProtectPayeeAccountEncryptsAndMasks(t *testing.T) {
	testKey := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("test-key", 4)))
	if err := os.Setenv("WITHDRAWAL_ACCOUNT_ENCRYPTION_KEY", testKey); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Unsetenv("WITHDRAWAL_ACCOUNT_ENCRYPTION_KEY") })
	masked, ref, err := protectPayeeAccount("13800138000")
	if err != nil {
		t.Fatal(err)
	}
	if masked != "*******8000" || !strings.HasPrefix(ref, "v1:") || strings.Contains(ref, "13800138000") {
		t.Fatalf("unexpected protected account: masked=%q ref=%q", masked, ref)
	}
}

func TestProtectPayeeAccountRequiresDedicatedKey(t *testing.T) {
	_ = os.Unsetenv("WITHDRAWAL_ACCOUNT_ENCRYPTION_KEY")
	if _, _, err := protectPayeeAccount("13800138000"); err != ErrPayeeProtectionUnavailable {
		t.Fatalf("error=%v, want unavailable", err)
	}
}
