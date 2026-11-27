package prelaunchreset

import (
	"errors"
	"regexp"
	"time"
)

var grantDatabasePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,63}$`)
var grantUUIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var grantSHA1Pattern = regexp.MustCompile(`^[0-9a-f]{40}$`)
var grantSHA256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// GrantPayload is the fixed-order JSON payload signed by an offline approver.
// Field order and tags are part of the v1 signature contract.
type GrantPayload struct {
	Version              string    `json:"version"`
	GrantID              string    `json:"grant_id"`
	Target               string    `json:"target"`
	DatabaseName         string    `json:"database_name"`
	ServerUUID           string    `json:"server_uuid"`
	CandidateSHA         string    `json:"candidate_sha"`
	AuthoritativeMainSHA string    `json:"authoritative_main_sha"`
	SnapshotSHA256       string    `json:"snapshot_sha256"`
	EvidenceSHA256       string    `json:"evidence_sha256"`
	DestroyScope         string    `json:"destroy_scope"`
	IssuedAt             time.Time `json:"issued_at"`
	ExpiresAt            time.Time `json:"expires_at"`
}

type SignedGrant struct {
	Grant     GrantPayload `json:"grant"`
	Signature string       `json:"signature"`
}

func ValidateGrantBinding(grant GrantPayload) error {
	if grant.Version != "unaapi.prelaunch-rebuild-grant.v1" || grant.Target != "prelaunch-rehearsal" ||
		!grantDatabasePattern.MatchString(grant.DatabaseName) || grant.DestroyScope != "database:"+grant.DatabaseName ||
		!grantUUIDPattern.MatchString(grant.ServerUUID) || !grantSHA1Pattern.MatchString(grant.CandidateSHA) ||
		!grantSHA1Pattern.MatchString(grant.AuthoritativeMainSHA) || !grantSHA256Pattern.MatchString(grant.SnapshotSHA256) ||
		!grantSHA256Pattern.MatchString(grant.EvidenceSHA256) {
		return errors.New("grant exact-target binding is incomplete or invalid")
	}
	return nil
}
