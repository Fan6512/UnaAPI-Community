package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/prelaunchreset"
)

// The real approval key must be installed by a separately reviewed source change.
// It is deliberately absent from this candidate; neither CLI nor evidence can set it.
const approvedGrantPublicKeyHex = ""
const consumedGrantDirectory = "/var/lib/unaapi/prelaunch-rebuild/consumed"

var grantIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

type authorizationTrust struct {
	publicKey  ed25519.PublicKey
	receiptDir string
}

func productionAuthorizationTrust() authorizationTrust {
	key, _ := hex.DecodeString(approvedGrantPublicKeyHex)
	return authorizationTrust{publicKey: key, receiptDir: consumedGrantDirectory}
}

type grantPayload = prelaunchreset.GrantPayload
type signedGrant = prelaunchreset.SignedGrant

func readSignedGrant(path string, trust authorizationTrust, expected grantPayload, now time.Time) (signedGrant, error) {
	if len(trust.publicKey) != ed25519.PublicKeySize {
		return signedGrant{}, errors.New("trusted authorization public key is not installed")
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) > 8192 {
		return signedGrant{}, errors.New("read bounded authorization grant")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var signed signedGrant
	if err := decoder.Decode(&signed); err != nil || decoder.Decode(new(any)) != io.EOF {
		return signedGrant{}, errors.New("decode authorization grant")
	}
	grant := signed.Grant
	if prelaunchreset.ValidateGrantBinding(grant) != nil || !grantIDPattern.MatchString(grant.GrantID) ||
		grant.Target != expected.Target || grant.DatabaseName != expected.DatabaseName ||
		grant.ServerUUID != expected.ServerUUID || grant.CandidateSHA != expected.CandidateSHA ||
		grant.AuthoritativeMainSHA != expected.AuthoritativeMainSHA ||
		grant.SnapshotSHA256 != expected.SnapshotSHA256 || grant.EvidenceSHA256 != expected.EvidenceSHA256 ||
		grant.DestroyScope != "database:"+expected.DatabaseName {
		return signedGrant{}, errors.New("authorization grant scope or binding mismatch")
	}
	if grant.IssuedAt.IsZero() || grant.IssuedAt.After(now) || now.Sub(grant.IssuedAt) > 30*time.Minute ||
		grant.ExpiresAt.IsZero() || !grant.ExpiresAt.After(now) || !grant.ExpiresAt.After(grant.IssuedAt) || grant.ExpiresAt.Sub(grant.IssuedAt) > 30*time.Minute {
		return signedGrant{}, errors.New("authorization grant expired or invalid")
	}
	signature, err := hex.DecodeString(signed.Signature)
	if err != nil || len(signature) != ed25519.SignatureSize {
		return signedGrant{}, errors.New("authorization signature encoding invalid")
	}
	message, _ := json.Marshal(grant)
	if !ed25519.Verify(trust.publicKey, message, signature) {
		return signedGrant{}, errors.New("authorization signature invalid")
	}
	return signed, nil
}

func claimGrantReceipt(trust authorizationTrust, grant signedGrant) error {
	dir := trust.receiptDir
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0077 != 0 {
		return errors.New("trusted receipt directory missing or unsafe")
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || filepath.Clean(resolved) != filepath.Clean(dir) {
		return errors.New("trusted receipt directory has a reparse ancestor")
	}
	if !grantIDPattern.MatchString(grant.Grant.GrantID) {
		return errors.New("authorization grant ID invalid")
	}
	path := filepath.Join(dir, grant.Grant.GrantID+".json")
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return errors.New("authorization grant already consumed or receipt unavailable")
	}
	defer file.Close()
	message, _ := json.Marshal(grant.Grant)
	sum := sha256.Sum256(message)
	record := struct {
		GrantID string `json:"grant_id"`
		SHA256  string `json:"signed_payload_sha256"`
	}{grant.Grant.GrantID, hex.EncodeToString(sum[:])}
	encoded, _ := json.Marshal(record)
	if _, err := file.Write(append(encoded, '\n')); err != nil {
		return errors.New("persist authorization receipt")
	}
	if err := file.Sync(); err != nil {
		return errors.New("sync authorization receipt")
	}
	parent, err := os.Open(dir)
	if err != nil {
		return errors.New("open authorization receipt directory for sync")
	}
	defer parent.Close()
	if err := parent.Sync(); err != nil {
		return errors.New("sync authorization receipt directory")
	}
	return nil
}
