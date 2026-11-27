package isolation

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	billingmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
)

func TestP1IndependentKeysAndUniqueBilling(t *testing.T) {
	testABRealForkUsageAndUniqueBilling(t, true, true)
}

type p1FailSecondChannelOnce struct {
	channeladmin.Repository
	failed bool
}

func (r *p1FailSecondChannelOnce) ApplyChannelMutation(ctx context.Context, command channeladmin.ChannelMutation) (channeladmin.Channel, error) {
	if strings.HasSuffix(command.Channel.Name, "-backup") && !r.failed {
		r.failed = true
		return channeladmin.Channel{}, errors.New("synthetic transient channel write failure")
	}
	return r.Repository.ApplyChannelMutation(ctx, command)
}

type p1PublicResolver struct{}

func (p1PublicResolver) LookupIPAddr(context.Context, string) ([]net.IPAddr, error) {
	return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
}

func p1DiscoveryTester(stubURL string) channeladmin.ConnectionTester {
	return channeladmin.ConnectionTester{Policy: channeladmin.TargetPolicy{
		AllowHTTP: true, AllowedHosts: []string{"api.example.com"}, Resolver: p1PublicResolver{},
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, network, strings.TrimPrefix(stubURL, "http://"))
		},
	}}
}

func p1CreateIndependentBatch(t *testing.T, ctx context.Context, service *channeladmin.Service, db *sql.DB, repo *billingmysql.Repository, ring secretbox.Keyring, actor channeladmin.Actor, name string) (channeladmin.Channel, channeladmin.Channel) {
	t.Helper()
	first := channeladmin.ChannelInput{Name: name, Provider: "una", AdapterType: "openai-compatible", BaseURL: "http://api.example.com", Settings: json.RawMessage(`{"group":"default"}`), DefaultPriority: 100, DefaultWeight: 1, Status: "active"}
	second := first
	second.Name += "-backup"
	second.DefaultPriority = 50
	request := channeladmin.BatchChannelRequest{Reason: "isolated independent Key batch", Items: []channeladmin.BatchChannelItem{
		{ItemID: "primary", Channel: first, Credential: "synthetic-upstream-key"},
		{ItemID: "backup", Channel: second, Credential: "synthetic-backup-key"},
	}}
	const key = "p1c-batch-independent-0001"
	preview, err := service.PreviewBatchChannels(actor, request, key)
	must(t, err)
	request.PreviewHash = preview.PreviewHash
	partial, err := service.ApplyBatchChannels(ctx, actor, request, key)
	must(t, err)
	if len(partial) != 2 || partial[0].Status != "applied" || partial[1].Status != "failed" {
		t.Fatal("transient per-item failure not isolated")
	}
	result, err := service.ApplyBatchChannels(ctx, actor, request, key)
	must(t, err)
	if len(result) != 2 || result[0].Channel == nil || result[1].Channel == nil || result[0].Channel.ID != partial[0].Channel.ID || result[0].Channel.ID == result[1].Channel.ID {
		t.Fatal("partial retry did not preserve independent identities")
	}
	encoded, err := json.Marshal(struct {
		Preview any
		Results any
	}{preview, result})
	must(t, err)
	for i, item := range request.Items {
		channel := result[i].Channel
		if bytes.Contains(encoded, []byte(item.Credential)) {
			t.Fatal("batch response leaked credential")
		}
		envelope, _, e := repo.GetCredentialEnvelope(ctx, channel.ID)
		must(t, e)
		plaintext, e := ring.Open(secretbox.Sealed{KEKVersion: envelope.KEKVersion, Nonce: envelope.Nonce, Ciphertext: envelope.Ciphertext}, channeladmin.CredentialAAD(channel.ID))
		must(t, e)
		matches := string(plaintext) == item.Credential
		clear(plaintext)
		if !matches {
			t.Fatal("Key crossed account boundary")
		}
		if _, e = ring.Open(secretbox.Sealed{KEKVersion: envelope.KEKVersion, Nonce: envelope.Nonce, Ciphertext: envelope.Ciphertext}, channeladmin.CredentialAAD(result[1-i].Channel.ID)); e == nil {
			t.Fatal("cross-account credential AAD accepted")
		}
		var raw string
		must(t, db.QueryRowContext(ctx, "SELECT CAST(secret_envelope AS CHAR) FROM channel_credentials WHERE channel_id=?", channel.ID).Scan(&raw))
		if strings.Contains(raw, item.Credential) {
			t.Fatal("plaintext Key persisted")
		}
	}
	replay, err := service.ApplyBatchChannels(ctx, actor, request, key)
	must(t, err)
	for i := range result {
		if replay[i].Channel.ID != result[i].Channel.ID {
			t.Fatal("batch replay duplicated identity")
		}
	}
	var count int
	must(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM upstream_channels").Scan(&count))
	if count != 2 {
		t.Fatalf("batch retry created %d channels", count)
	}
	modelsA, err := service.ListUpstreamModels(ctx, result[0].Channel.ID)
	must(t, err)
	modelsB, err := service.ListUpstreamModels(ctx, result[1].Channel.ID)
	must(t, err)
	if strings.Join(modelsA, ",") != "ab-upstream" || strings.Join(modelsB, ",") != "ab-upstream,backup-only" {
		t.Fatal("Key-specific discovery permissions mixed")
	}
	if _, err = service.VerifyUpstreamModel(ctx, result[0].Channel.ID, "backup-only"); !errors.Is(err, channeladmin.ErrUpstreamModelMissing) {
		t.Fatal("one Key inherited another Key's model permission")
	}
	first.Status = "disabled"
	disabled, err := service.Update(ctx, actor, result[0].Channel.ID, result[0].Channel.DesiredVersion, first, "isolated disable one Key", "p1c-disable-primary-0001")
	must(t, err)
	healthy, err := service.Get(ctx, result[1].Channel.ID)
	must(t, err)
	if healthy.Status != "active" {
		t.Fatal("Business disable affected healthy Key")
	}
	first.Status = "active"
	restored, err := service.Update(ctx, actor, disabled.ID, disabled.DesiredVersion, first, "restore isolated fixture", "p1c-restore-primary-0001")
	must(t, err)
	t.Log("actual MySQL batch: partial failure recovered same identities; two independent encrypted envelopes/AAD; per-Key discovery; independent Business status; no plaintext in response/storage")
	return restored, *result[1].Channel
}

func p1AwaitNativeChannelStatus(t *testing.T, ctx context.Context, db *sql.DB, id uint64, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var status int
		must(t, db.QueryRowContext(ctx, "SELECT status FROM channels WHERE id=?", id).Scan(&status))
		if status == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("native channel=%d status=%d want=%d", id, status, want)
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
}
