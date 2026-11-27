package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/prelaunchreset"
)

func TestSignGrantUsesTemporaryPrivateKeyAndExclusiveOutput(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	keyPath, inputPath, outputPath := filepath.Join(dir, "offline-key.pem"), filepath.Join(dir, "grant-input.json"), filepath.Join(dir, "grant-signed.json")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0600); err != nil {
		t.Fatal(err)
	}
	input := prelaunchreset.GrantPayload{
		Version: "unaapi.prelaunch-rebuild-grant.v1", Target: "prelaunch-rehearsal", DatabaseName: "unaapi_batch5_signer",
		DestroyScope: "database:unaapi_batch5_signer", ServerUUID: "e2845f42-b9d5-11f1-b82a-2e76812429eb",
		CandidateSHA: strings.Repeat("a", 40), AuthoritativeMainSHA: strings.Repeat("b", 40),
		SnapshotSHA256: strings.Repeat("c", 64), EvidenceSHA256: strings.Repeat("d", 64),
	}
	raw, _ := json.Marshal(input)
	if err := os.WriteFile(inputPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"--input", inputPath, "--private-key-file", keyPath, "--output", outputPath}
	if err := run(args); err != nil {
		t.Fatal(err)
	}
	if err := run(args); err == nil {
		t.Fatal("existing signed grant overwritten")
	}
	signedRaw, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatal(err)
	}
	var signed prelaunchreset.SignedGrant
	if err := json.Unmarshal(signedRaw, &signed); err != nil {
		t.Fatal(err)
	}
	if len(signed.Grant.GrantID) != 32 || signed.Grant.ExpiresAt.Sub(signed.Grant.IssuedAt) != 15*time.Minute {
		t.Fatal("grant ID or lifetime invalid")
	}
	message, _ := json.Marshal(signed.Grant)
	signature, _ := hex.DecodeString(signed.Signature)
	if !ed25519.Verify(publicKey, message, signature) {
		t.Fatal("signed grant did not verify")
	}
}
