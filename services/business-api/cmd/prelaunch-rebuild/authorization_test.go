package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOfflineGrantVerificationAndOneTimeReceipt(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "consumed")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	trust := authorizationTrust{publicKey: publicKey, receiptDir: dir}
	now := time.Now().UTC().Truncate(time.Second)
	grant := grantPayload{
		Version: "unaapi.prelaunch-rebuild-grant.v1", GrantID: strings.Repeat("a", 32),
		Target: "prelaunch-rehearsal", DatabaseName: "unaapi_batch5_grant_test", ServerUUID: "e2845f42-b9d5-11f1-b82a-2e76812429eb",
		CandidateSHA: strings.Repeat("b", 40), AuthoritativeMainSHA: strings.Repeat("c", 40),
		SnapshotSHA256: strings.Repeat("d", 64), EvidenceSHA256: strings.Repeat("e", 64),
		DestroyScope: "database:unaapi_batch5_grant_test", IssuedAt: now.Add(-time.Minute), ExpiresAt: now.Add(20 * time.Minute),
	}
	path := filepath.Join(t.TempDir(), "grant.json")
	write := func(signed signedGrant) {
		t.Helper()
		raw, _ := json.Marshal(signed)
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	sign := func(value grantPayload) signedGrant {
		raw, _ := json.Marshal(value)
		return signedGrant{Grant: value, Signature: hex.EncodeToString(ed25519.Sign(privateKey, raw))}
	}
	valid := sign(grant)
	write(valid)
	if _, err := readSignedGrant(path, trust, grant, now); err != nil {
		t.Fatal(err)
	}
	if _, err := readSignedGrant(path, productionAuthorizationTrust(), grant, now); err == nil {
		t.Fatal("missing production trust anchor accepted grant")
	}
	if err := claimGrantReceipt(trust, valid); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, grant.GrantID+".json")); err != nil || !strings.Contains(string(raw), `"grant_id":"`+grant.GrantID+`"`) {
		t.Fatal("durable grant receipt missing")
	}
	if err := claimGrantReceipt(trust, valid); err == nil {
		t.Fatal("grant replay accepted")
	}
	if err := claimGrantReceipt(authorizationTrust{publicKey: publicKey, receiptDir: filepath.Join(t.TempDir(), "missing")}, valid); err == nil {
		t.Fatal("missing trusted receipt directory accepted")
	}
	for name, mutate := range map[string]func(*signedGrant){
		"payload tamper":   func(s *signedGrant) { s.Grant.DatabaseName = "other" },
		"signature tamper": func(s *signedGrant) { s.Signature = strings.Repeat("0", 128) },
	} {
		t.Run(name, func(t *testing.T) {
			changed := valid
			mutate(&changed)
			write(changed)
			if _, err := readSignedGrant(path, trust, grant, now); err == nil {
				t.Fatal("tampered grant accepted")
			}
		})
	}
	for name, mutate := range map[string]func(*grantPayload){
		"scope":     func(g *grantPayload) { g.DestroyScope = "database:other" },
		"candidate": func(g *grantPayload) { g.CandidateSHA = strings.Repeat("0", 40) },
		"snapshot":  func(g *grantPayload) { g.SnapshotSHA256 = strings.Repeat("0", 64) },
		"server":    func(g *grantPayload) { g.ServerUUID = "other" },
		"expired":   func(g *grantPayload) { g.ExpiresAt = now.Add(-time.Second) },
	} {
		t.Run(name, func(t *testing.T) {
			changed := grant
			mutate(&changed)
			write(sign(changed))
			if _, err := readSignedGrant(path, trust, grant, now); err == nil {
				t.Fatal("misbound grant accepted")
			}
		})
	}
	write(valid)
	if _, err := readSignedGrant(path, trust, grant, now); err != nil {
		t.Fatal(err)
	}
}
