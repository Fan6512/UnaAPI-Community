package risk

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDomainSetNormalizesIDNAndRejectsInvalidEntries(t *testing.T) {
	dir := t.TempDir()
	valid := filepath.Join(dir, "valid.txt")
	if err := os.WriteFile(valid, []byte("# managed list\nMAIL.TEST\n例子.测试\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	set, err := LoadDomainSet(valid)
	if err != nil {
		t.Fatal(err)
	}
	if set.Count() != 2 || !set.IsDisposable("mail.test") || !set.IsDisposable("例子.测试") {
		t.Fatalf("domain set was not normalized: count=%d", set.Count())
	}

	for _, entry := range []string{"localhost", "https://mail.test", "-mail.test", "mail..test", "mail_test.example"} {
		t.Run(entry, func(t *testing.T) {
			path := filepath.Join(dir, "invalid.txt")
			if err := os.WriteFile(path, []byte(entry+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadDomainSet(path); err == nil {
				t.Fatalf("invalid entry %q was accepted", entry)
			}
		})
	}
}
