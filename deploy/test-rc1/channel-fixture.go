// Test-only fixture: copy inside services/business-api before compiling so Go
// internal imports stay within their owner. Never ship this binary in Business.
package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	billingmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
	_ "github.com/go-sql-driver/mysql"
)

func main() {
	if err := seed(); err != nil {
		// SQL/driver errors may contain generated credentials or DSNs.
		fmt.Fprintln(os.Stderr, "synthetic channel producer fixture failed; raw details withheld")
		os.Exit(1)
	}
}

func seed() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := sql.Open("mysql", os.Getenv("MYSQL_DSN"))
	if err != nil {
		return err
	}
	defer db.Close()
	var database string
	if err = db.QueryRowContext(ctx, "SELECT DATABASE()").Scan(&database); err != nil {
		return err
	}
	if os.Getenv("TEST_RC1_FIXTURE") != "1" || database != "unaapi" {
		return fmt.Errorf("isolated RC1 fixture required")
	}
	ring, err := secretbox.LoadKeyringFile("/run/test-channel-keyring.json", true)
	if err != nil {
		return err
	}
	channel, mapping, actorID := strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("9", 32)
	// Closed synthetic actor cannot authenticate; no user-provision event emitted.
	if _, err = db.ExecContext(ctx, `INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,'rc1-channel-fixture@unaapi.invalid','not-a-password-hash','admin','closed','ready')`, actorID); err != nil {
		return err
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO model_pricing(id,model,display_name,provider,type,pricing_unit,input_price,output_price,serving) VALUES(?,'rc0-worker-model','Synthetic','cmcc','text','per_token',1,1,TRUE)`, strings.Repeat("e", 32)); err != nil {
		return err
	}
	credential := "synthetic-worker-key"
	sealed, err := ring.Seal([]byte(credential), channeladmin.CredentialAAD(channel))
	if err != nil {
		return err
	}
	fingerprint := sha256.Sum256([]byte(credential))
	repo, actor := billingmysql.New(db), channeladmin.Actor{UserID: actorID, Role: "admin"}
	_, err = repo.ApplyChannelMutation(ctx, channeladmin.ChannelMutation{
		Kind: "create", Channel: channeladmin.Channel{ID: channel, Name: "rc0-worker-channel", Provider: "cmcc", AdapterType: "openai-compatible", BaseURL: "http://fake:8080", Settings: json.RawMessage(`{}`), Status: "active", DefaultWeight: 1},
		Envelope: &channeladmin.SecretEnvelope{KEKVersion: sealed.KEKVersion, Nonce: sealed.Nonce, Ciphertext: sealed.Ciphertext},
		Credential: &channeladmin.CredentialMetadata{SecretKEKVersion: sealed.KEKVersion, SecretFingerprint: hex.EncodeToString(fingerprint[:])},
		Actor: actor, Reason: "isolated RC1 Worker fixture", IdempotencyKey: "rc1-channel-create", RequestHash: strings.Repeat("f", 64), At: time.Now().UTC(),
	})
	if err != nil {
		return err
	}
	var classification string
	if err = db.QueryRowContext(ctx, `SELECT classification FROM channel_mirror_state WHERE channel_id=?`, channel).Scan(&classification); err != nil {
		return err
	}
	if classification != "ready" {
		return fmt.Errorf("create producer did not register ready")
	}
	ratio, err := billing.ParseRatio("1.0000")
	if err != nil {
		return err
	}
	_, err = repo.ApplyMappingMutation(ctx, channeladmin.MappingMutation{
		Create: true, Mapping: billing.ChannelMapping{ID: mapping, ChannelID: channel, Model: "rc0-worker-model", UpstreamModel: "deepseek-v4-flash", Weight: 1, CostRatio: ratio, Status: billing.MappingActive},
		Actor: actor, Reason: "isolated RC1 Worker fixture", IdempotencyKey: "rc1-mapping-create", RequestHash: strings.Repeat("f", 64), At: time.Now().UTC(),
	})
	return err
}
