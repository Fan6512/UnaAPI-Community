package imageapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

func claimTestFixed() billing.FixedImageSnapshot {
	at := time.Now().UTC().Add(-time.Hour)
	return billing.FixedImageSnapshot{
		PricingID: "price-id", Revision: 1, Supplier: "synthetic", Model: "public-image", MappingID: "mapping-id", MappingVersion: 2,
		UpstreamModel: "upstream-image", ChannelID: 7,
		Contract: billing.FixedImageContract{
			Version: 1, State: "confirmed", Scope: "real", Supplier: "synthetic", UpstreamModel: "upstream-image",
			ChannelID: "channel-id", BaseURL: "https://supplier.invalid", CredentialFingerprint: strings.Repeat("a", 64),
			Currency: "CNY", Unit: billing.PerImage, Operation: "generation", Size: "NOT_APPLICABLE",
			AllAllowedSizesConfirmed: true, PriceSource: "fixture", RulesSource: "fixture", ContractVersion: "fixture-v1",
			EffectiveFrom: at, SuccessRule: "final_output", ZeroOutputRule: "hold", FailureRule: "hold",
			TimeoutRule: "hold", PartialRule: "hold", InputImageRule: "NOT_APPLICABLE",
		},
	}
}

func TestCommercialClaimChecksCurrentAdmissionBeforeForward(t *testing.T) {
	fixed := claimTestFixed()
	raw, err := json.Marshal(fixed)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, state string
		allowed     bool
	}{
		{name: "valid legacy ready to forward", state: "reserved", allowed: true},
		{name: "already HOLD is not submitted twice", state: "hold"},
		{name: "terminal replay is not submitted twice", state: "charged"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT state,user_id,api_key_id").WithArgs("request-id").
				WillReturnRows(sqlmock.NewRows([]string{"state", "user_id", "api_key_id"}).
					AddRow(tc.state, "user-id", "key-id"))
			if tc.state == "reserved" {
				mock.ExpectQuery("SELECT k.user_id,COALESCE").WithArgs("key-id", "user-id").
					WillReturnRows(sqlmock.NewRows([]string{"user_id", "newapi_token_id"}).AddRow("user-id", "77"))
				mock.ExpectQuery("SELECT request_id,user_id,api_key_id,body_digest").WithArgs("request-id").
					WillReturnRows(sqlmock.NewRows([]string{"request_id", "user_id", "api_key_id", "body_digest", "model", "state", "freeze_id", "sources", "provider_request_id", "created_at", "result_json", "token_id", "fork_request_id", "frozen_pricing", "sale_amount", "fixed_image"}).
						AddRow("request-id", "user-id", "key-id", strings.Repeat("b", 64), "public-image", tc.state, "freeze-id", []byte(`{}`), "", time.Now().UTC(), nil, "77", "", nil, "0.5000", raw))
				mock.ExpectQuery("SELECT id,model,revision,status,v1_status,serving FROM model_pricing").WithArgs("public-image").
					WillReturnRows(sqlmock.NewRows([]string{"id", "model", "revision", "status", "v1_status", "serving"}).
						AddRow("price-id", "public-image", 1, "active", "enabled", true))
				mock.ExpectQuery("SELECT status,provider,base_url,desired_version,synced_version FROM upstream_channels").WithArgs("channel-id").
					WillReturnRows(sqlmock.NewRows([]string{"status", "provider", "base_url", "desired_version", "synced_version"}).
						AddRow("active", "synthetic", "https://supplier.invalid", 1, 1))
				mock.ExpectQuery("SELECT secret_fingerprint FROM channel_credentials").WithArgs("channel-id").
					WillReturnRows(sqlmock.NewRows([]string{"secret_fingerprint"}).AddRow(strings.Repeat("a", 64)))
				mock.ExpectQuery("SELECT status,verification_evidence,model,channel_id").WithArgs("mapping-id").
					WillReturnRows(sqlmock.NewRows([]string{"status", "evidence", "model", "channel_id", "version", "upstream", "remote", "synced", "confirmed_operation"}).
						AddRow("active", "{}", "public-image", "channel-id", 2, "upstream-image", 7, 2, "mirror-op"))
				mock.ExpectQuery("SELECT id FROM channel_mirror_operations").WithArgs("mirror-op", "mapping-id", "channel-id", uint64(2), uint64(1), uint64(7)).
					WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("mirror-op"))
				mock.ExpectExec("UPDATE image_api_reservations SET state='hold'").WithArgs(sqlmock.AnyArg(), "request-id").
					WillReturnResult(sqlmock.NewResult(0, 1))
			}
			mock.ExpectCommit()
			s := New(db)
			s.commercial = true
			claimed, err := s.Claim(context.Background(), "request-id")
			if tc.allowed && (err != nil || !claimed) || !tc.allowed && (err != nil || claimed) {
				t.Fatalf("state=%s claimed=%v error=%v", tc.state, claimed, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCommercialClaimMySQL(t *testing.T) {
	db := newReservationTestDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := db.ExecContext(ctx, q, args...)
		must(t, err)
	}
	user, key, price, channel, mapping, op := strings.Repeat("1", 32), strings.Repeat("2", 32), strings.Repeat("3", 32),
		strings.Repeat("4", 32), strings.Repeat("5", 32), strings.Repeat("6", 32)
	const model, upstream = "commercial-claim-image", "synthetic-upstream"
	exec("INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,'claim@example.invalid','fixture','user','active','ready')", user)
	exec("INSERT INTO wallets(id,user_id,balance,freeze_balance,version) VALUES(?,?,2.0000,0,1)", user, user)
	secret, rawKey := strings.Repeat("s", 32), "sk-una-"+strings.Repeat("k", 40)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(rawKey))
	exec(`INSERT INTO api_keys(id,user_id,name,provision_operation_id,newapi_token_id,status,key_hash_lookup,hmac_version)
 VALUES(?,?,'fixture',?,'77','active',?,'v1')`, key, user, key, hex.EncodeToString(mac.Sum(nil)))
	at := time.Now().UTC().Truncate(time.Second)
	unit, cost := billing.Price(500000), billing.Price(100000)
	pricing := billing.ProjectAdminPricing(billing.VersionedModelPricing{Revision: 1, Pricing: billing.ModelPricing{
		ID: price, Model: model, DisplayName: model, Provider: "synthetic", Type: billing.TypeImage, Unit: billing.PerImage,
		UnitPrice: &unit, CostUnitPrice: &cost, CacheHitRatio: billing.FullPrice, Status: billing.PricingActive,
		V1Status: billing.V1Enabled, Serving: true, CreatedAt: at, UpdatedAt: at,
	}})
	pricingJSON, err := json.Marshal(pricing)
	must(t, err)
	exec(`INSERT INTO model_pricing(id,model,display_name,provider,type,pricing_unit,unit_price,cost_unit_price,v1_status,serving)
 VALUES(?,?,?,'synthetic','image','per_image',?,?,'enabled',TRUE)`, price, model, model, unit.String(), cost.String())
	exec("INSERT INTO model_pricing_revisions(id,model,revision,snapshot,reason) VALUES(?,?,1,?,'fixture')", price, model, pricingJSON)
	const baseURL = "https://supplier.invalid"
	fingerprint := strings.Repeat("a", 64)
	exec(`INSERT INTO upstream_channels(id,name,provider,adapter_type,base_url,settings,synced_version)
 VALUES(?,'claim-fixture','synthetic','openai-compatible',?,'{}',1)`, channel, baseURL)
	exec("INSERT INTO channel_credentials(channel_id,secret_envelope,secret_kek_version,secret_fingerprint) VALUES(?,'{}','v1',?)", channel, fingerprint)
	contract := billing.FixedImageContract{
		Version: 1, State: "confirmed", Scope: "real", Supplier: "synthetic", UpstreamModel: upstream, ChannelID: channel,
		BaseURL: baseURL, CredentialFingerprint: fingerprint, Currency: "CNY", Unit: billing.PerImage, Operation: "generation",
		Size: "NOT_APPLICABLE", AllAllowedSizesConfirmed: true, PriceSource: "fixture", RulesSource: "fixture",
		ContractVersion: "fixture-v1", EffectiveFrom: at.Add(-time.Hour), SuccessRule: "final_output", ZeroOutputRule: "hold",
		FailureRule: "hold", TimeoutRule: "hold", PartialRule: "hold", InputImageRule: "NOT_APPLICABLE",
	}
	evidence, err := json.Marshal(map[string]any{"image_contract": contract})
	must(t, err)
	exec(`INSERT INTO channel_mappings(id,model,channel_id,channel_name,newapi_channel_id,upstream_model,synced_version,verification_evidence)
 VALUES(?,?,?,'claim-fixture',7,?,1,?)`, mapping, model, channel, upstream, evidence)
	exec("INSERT INTO channel_mirror_state(channel_id,classification,remote_channel_id) VALUES(?,'ready',7)", channel)
	enabled := true
	fixed := billing.FixedImageSnapshot{
		PricingID: price, Revision: 1, Supplier: "synthetic", Model: model, UpstreamModel: upstream, MappingID: mapping, MappingVersion: 1,
		ChannelID: 7, CostRatio: billing.FullPrice, UnitPrice: unit, ProcurementPrice: cost, PublishedAt: at.Add(-time.Minute), Contract: contract,
	}
	snapshot, err := json.Marshal(billing.MirrorExecutionSnapshot{
		Version: 1, GateOperationID: op, Pricing: pricing, MappingID: mapping, MappingVersion: 1, UpstreamModel: upstream,
		CostRatio: "1.0000", GateGeneration: 1, Accepting: true, MappingEnabled: &enabled, FixedImage: &fixed,
	})
	must(t, err)
	exec(`INSERT INTO channel_mirror_operations(id,channel_id,mapping_id,mapping_version,channel_version,request_fingerprint,
 request_envelope,status,remote_channel_id,confirmed_at,execution_snapshot) VALUES(?,?,?,1,1,REPEAT('1',64),'{}','applied',7,UTC_TIMESTAMP(6),?)`, op, channel, mapping, snapshot)
	exec("UPDATE channel_mappings SET confirmed_mirror_operation_id=? WHERE id=?", op, mapping)

	var forkCalls atomic.Int32
	mockFork := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forkCalls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/v1/images/generations" || r.Header.Get("X-Una-Image-Binding") != price+":1:"+mapping+":1:7" {
			t.Error("unexpected Fork request identity")
		}
		w.Header().Set("X-Oneapi-Request-Id", "fixture-fork-claim")
		_, _ = w.Write([]byte(`{"data":[{"url":"https://image.invalid/one.png"}]}`))
	}))
	defer mockFork.Close()
	h := newForkHandler(db, mockFork.URL, secret, "v1", "", "", true)
	body := `{"model":"commercial-claim-image","prompt":"synthetic","n":1}`
	digest := sha256.Sum256([]byte(body))
	reserve := func(id string) Record {
		t.Helper()
		record, err := h.Service.ReservePriced(ctx, user, key, id, hex.EncodeToString(digest[:]), pricing)
		must(t, err)
		return record
	}
	invoke := func(id string) int {
		req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(body)).WithContext(ctx)
		req.Header.Set("Authorization", "Bearer "+rawKey)
		req.Header.Set("Idempotency-Key", id)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	type walletFacts struct {
		balance, frozen string
		ledgerEntries   int
	}
	currentWallet := func() walletFacts {
		t.Helper()
		var facts walletFacts
		must(t, db.QueryRowContext(ctx, `SELECT CAST(balance AS CHAR),CAST(freeze_balance AS CHAR),
 (SELECT COUNT(*) FROM transactions WHERE user_id=?) FROM wallets WHERE user_id=?`, user, user).
			Scan(&facts.balance, &facts.frozen, &facts.ledgerEntries))
		return facts
	}
	active := strings.Repeat("7", 32)
	original := reserve(active)
	before := currentWallet()
	var requests sync.WaitGroup
	start := make(chan struct{})
	for range 6 {
		requests.Add(1)
		go func() {
			defer requests.Done()
			<-start
			if code := invoke(active); code != http.StatusOK && code != http.StatusAccepted {
				t.Errorf("concurrent replay status=%d", code)
			}
		}()
	}
	close(start)
	requests.Wait()
	held, err := h.Service.Get(ctx, active)
	must(t, err)
	if forkCalls.Load() != 1 || held.State != "hold" || held.FreezeID != original.FreezeID ||
		held.Sources != original.Sources || !reflect.DeepEqual(held.Fixed, original.Fixed) || currentWallet() != before {
		t.Fatal("claim changed the frozen facts or forwarded more than once")
	}
	if invoke(active) != http.StatusOK || forkCalls.Load() != 1 || currentWallet() != before {
		t.Fatal("HOLD replay changed the original freeze or resubmitted")
	}
	_, err = h.Service.Resolve(ctx, active, active, true)
	must(t, err)
	charged := currentWallet()
	var consumeCount int
	must(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM transactions WHERE transaction_no=? AND related_transaction_id=? AND type='consume'",
		"image-resolve:"+active, original.FreezeID).Scan(&consumeCount))
	if consumeCount != 1 || charged.ledgerEntries != before.ledgerEntries+1 || charged.frozen != "0.0000" {
		t.Fatal("settlement must debit the original freeze once")
	}
	if invoke(active) != http.StatusOK || forkCalls.Load() != 1 || currentWallet() != charged {
		t.Fatal("charged replay modified accounting or forwarded")
	}
	released := strings.Repeat("8", 32)
	reserve(released)
	claimed, err := h.Service.Claim(ctx, released)
	must(t, err)
	if !claimed {
		t.Fatal("active mapping could not claim")
	}
	_, err = h.Service.Resolve(ctx, released, released, false)
	must(t, err)
	releasedWallet := currentWallet()
	if invoke(released) != http.StatusOK || forkCalls.Load() != 1 || currentWallet() != releasedWallet {
		t.Fatal("released replay modified accounting or forwarded")
	}

	withdrawn := strings.Repeat("9", 32)
	reserved := reserve(withdrawn)
	before = currentWallet()
	admin, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	must(t, err)
	defer admin.Rollback()
	var lockedModel string
	must(t, admin.QueryRowContext(ctx, "SELECT model FROM model_pricing WHERE model=? FOR UPDATE", model).Scan(&lockedModel))
	done := make(chan error, 1)
	go func() {
		claimed, err := h.Service.Claim(ctx, withdrawn)
		if claimed {
			done <- errors.New("withdrawn mapping claimed")
			return
		}
		done <- err
	}()
	var waiting bool
	for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline) && !waiting; {
		err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM performance_schema.data_lock_waits w
 JOIN performance_schema.data_locks l ON l.ENGINE_LOCK_ID=w.BLOCKING_ENGINE_LOCK_ID
 WHERE l.OBJECT_SCHEMA=DATABASE() AND l.OBJECT_NAME='model_pricing')`).Scan(&waiting)
		must(t, err)
		if !waiting {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if !waiting {
		t.Fatal("claim never reached the admin model lock")
	}
	_, err = admin.ExecContext(ctx, "UPDATE channel_mappings SET status='disabled',desired_version=desired_version+1 WHERE id=?", mapping)
	must(t, err)
	must(t, admin.Commit())
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("concurrent withdrawal returned %v, want a committed release", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if code := invoke(withdrawn); code != http.StatusConflict {
		t.Fatalf("withdrawn replay status=%d", code)
	}
	after, err := h.Service.Get(ctx, withdrawn)
	must(t, err)
	refunded := currentWallet()
	var releaseCount int
	must(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM transactions WHERE transaction_no=? AND type='unfreeze' AND related_transaction_id=?",
		"image-resolve:"+withdrawn, reserved.FreezeID).Scan(&releaseCount))
	if after.State != "released" || after.FreezeID != reserved.FreezeID || after.Sources != reserved.Sources ||
		releaseCount != 1 || refunded.ledgerEntries != before.ledgerEntries+1 || refunded.frozen != "0.0000" || forkCalls.Load() != 1 {
		t.Fatal("withdrawn reservation must release the original freeze exactly once")
	}
	if invoke(withdrawn) != http.StatusConflict || currentWallet() != refunded || forkCalls.Load() != 1 {
		t.Fatal("released replay modified accounting or forwarded")
	}
	exec("UPDATE channel_mappings SET status='active',desired_version=1,synced_version=1 WHERE id=?", mapping)

	// Revoked key: the unsubmitted freeze returns to its original sources.
	revoked := strings.Repeat("a", 32)
	revokedRecord := reserve(revoked)
	before = currentWallet()
	exec("UPDATE api_keys SET status='revoked',revoked_at=UTC_TIMESTAMP(6) WHERE id=?", key)
	claimed, err = h.Service.Claim(ctx, revoked)
	if err != nil || claimed {
		t.Fatalf("revoked key claim claimed=%v err=%v", claimed, err)
	}
	revokedAfter, err := h.Service.Get(ctx, revoked)
	must(t, err)
	revokedWallet := currentWallet()
	if revokedAfter.State != "released" || revokedAfter.Sources != revokedRecord.Sources ||
		revokedWallet.ledgerEntries != before.ledgerEntries+1 || revokedWallet.frozen != "0.0000" {
		t.Fatal("revoked key must refund the original freeze once")
	}
	exec("UPDATE api_keys SET status='active',revoked_at=NULL WHERE id=?", key)

	// Expired contract: a reserved snapshot past effective_until is released.
	expired := strings.Repeat("c", 32)
	expiredRecord := reserve(expired)
	before = currentWallet()
	exec("UPDATE image_api_reservations SET fixed_image=JSON_SET(fixed_image,'$.contract.effective_until',?) WHERE request_id=?",
		time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano), expired)
	claimed, err = h.Service.Claim(ctx, expired)
	if err != nil || claimed {
		t.Fatalf("expired contract claim claimed=%v err=%v", claimed, err)
	}
	expiredAfter, err := h.Service.Get(ctx, expired)
	must(t, err)
	if expiredAfter.State != "released" || expiredAfter.Sources != expiredRecord.Sources ||
		currentWallet().ledgerEntries != before.ledgerEntries+1 {
		t.Fatal("expired contract must refund the original freeze once")
	}

	// Credential rotation and channel mirror lag are definite rejections.
	for _, tc := range []struct {
		name, id, query string
		args            []any
	}{
		{name: "credential rotated", id: strings.Repeat("d", 32), query: "UPDATE channel_credentials SET secret_fingerprint=? WHERE channel_id=?", args: []any{strings.Repeat("b", 64), channel}},
		{name: "channel mirror lag", id: strings.Repeat("e", 32), query: "UPDATE upstream_channels SET desired_version=desired_version+1 WHERE id=?", args: []any{channel}},
	} {
		record := reserve(tc.id)
		before = currentWallet()
		exec(tc.query, tc.args...)
		claimed, err := h.Service.Claim(ctx, tc.id)
		if err != nil || claimed {
			t.Fatalf("%s claim claimed=%v err=%v", tc.name, claimed, err)
		}
		got, err := h.Service.Get(ctx, tc.id)
		must(t, err)
		if got.State != "released" || got.Sources != record.Sources || currentWallet().ledgerEntries != before.ledgerEntries+1 {
			t.Fatalf("%s must refund the original freeze once", tc.name)
		}
		exec("UPDATE channel_credentials SET secret_fingerprint=? WHERE channel_id=?", fingerprint, channel)
		exec("UPDATE upstream_channels SET desired_version=1,synced_version=1 WHERE id=?", channel)
	}

	// Concurrent claim and cancellation race on one reserved request: exactly
	// one terminal transition and one ledger entry may result.
	raced := strings.Repeat("f", 32)
	racedRecord := reserve(raced)
	before = currentWallet()
	exec("UPDATE channel_mappings SET status='disabled' WHERE id=?", mapping)
	var racers sync.WaitGroup
	raceStart := make(chan struct{})
	var claimedCount atomic.Int32
	for range 6 {
		racers.Add(1)
		go func() {
			defer racers.Done()
			<-raceStart
			claimed, err := h.Service.Claim(ctx, raced)
			if err != nil {
				t.Errorf("raced claim error: %v", err)
			}
			if claimed {
				claimedCount.Add(1)
			}
		}()
	}
	close(raceStart)
	racers.Wait()
	racedAfter, err := h.Service.Get(ctx, raced)
	must(t, err)
	racedWallet := currentWallet()
	if claimedCount.Load() != 0 || racedAfter.State != "released" || racedAfter.Sources != racedRecord.Sources ||
		racedWallet.ledgerEntries != before.ledgerEntries+1 || racedWallet.frozen != "0.0000" {
		t.Fatal("concurrent cancellation must release the original freeze exactly once")
	}
	exec("UPDATE channel_mappings SET status='active' WHERE id=?", mapping)

	// Even matching desired/synced versions cannot replace the exact applied ACK.
	missingACK := strings.Repeat("3", 32)
	ackRecord := reserve(missingACK)
	before = currentWallet()
	exec("UPDATE channel_mappings SET confirmed_mirror_operation_id=NULL WHERE id=?", mapping)
	claimed, err = h.Service.Claim(ctx, missingACK)
	must(t, err)
	ackAfter, err := h.Service.Get(ctx, missingACK)
	must(t, err)
	if claimed || ackAfter.State != "released" || ackAfter.Sources != ackRecord.Sources ||
		currentWallet().ledgerEntries != before.ledgerEntries+1 || currentWallet().frozen != "0.0000" {
		t.Fatal("missing applied Mirror ACK did not release the unsubmitted reservation")
	}
	exec("UPDATE channel_mappings SET confirmed_mirror_operation_id=? WHERE id=?", op, mapping)

	// A crash after reserve leaves a durable freeze; a fresh service instance
	// recovers it by claiming once, never by resubmitting a HOLD.
	restarted := strings.Repeat("0", 32)
	restartedRecord := reserve(restarted)
	restartedService := New(db)
	restartedService.commercial = true
	claimed, err = restartedService.Claim(ctx, restarted)
	must(t, err)
	if !claimed {
		t.Fatal("fresh service could not claim the durable reservation")
	}
	restartedHeld, err := restartedService.Get(ctx, restarted)
	must(t, err)
	if restartedHeld.State != "hold" || restartedHeld.FreezeID != restartedRecord.FreezeID || restartedHeld.Sources != restartedRecord.Sources {
		t.Fatal("recovered claim changed the frozen facts")
	}
	claimed, err = restartedService.Claim(ctx, restarted)
	must(t, err)
	if claimed {
		t.Fatal("HOLD was claimed twice")
	}

	// Two abandoned requests, with no HTTP retry, are recovered by the existing
	// reconciliation worker even after their Key is revoked. An old HOLD is not.
	staleRevoked, staleCrash := strings.Repeat("b", 32), strings.Repeat("1", 32)
	first := reserve(staleRevoked)
	second := reserve(staleCrash)
	old := time.Now().UTC().Add(-time.Hour)
	cutoff := time.Now().UTC().Add(-10 * time.Minute)
	exec("UPDATE image_api_reservations SET updated_at=? WHERE request_id IN (?,?,?)", old, staleRevoked, staleCrash, restarted)
	exec("UPDATE api_keys SET status='revoked',revoked_at=UTC_TIMESTAMP(6) WHERE id=?", key)
	before = currentWallet()
	cleanup := New(db)
	for range 2 {
		n, err := cleanup.ReleaseStaleReserved(ctx, cutoff, 1)
		must(t, err)
		if n != 1 {
			t.Fatalf("bounded stale release count=%d", n)
		}
	}
	n, err := cleanup.ReleaseStaleReserved(ctx, cutoff, 100)
	must(t, err)
	if n != 0 || currentWallet().ledgerEntries != before.ledgerEntries+2 || currentWallet().frozen != "0.5000" {
		t.Fatal("stale sweep was not bounded and idempotent or changed the old HOLD")
	}
	for _, original := range []Record{first, second} {
		got, err := cleanup.Get(ctx, original.RequestID)
		must(t, err)
		if got.State != "released" || got.Sources != original.Sources || got.FreezeID != original.FreezeID {
			t.Fatal("stale sweep did not restore original sources")
		}
	}
	gotHold, err := cleanup.Get(ctx, restarted)
	must(t, err)
	if gotHold.State != "hold" || gotHold.FreezeID != restartedRecord.FreezeID {
		t.Fatal("stale sweep touched HOLD")
	}
	exec("UPDATE api_keys SET status='active',revoked_at=NULL WHERE id=?", key)
	if invoke(staleRevoked) != http.StatusConflict || invoke(staleCrash) != http.StatusConflict || forkCalls.Load() != 1 {
		t.Fatal("cancelled request returned success or was submitted")
	}

	// Fresh reservations are not expired. Rollback of the common release
	// transaction must restore both the ledger and the reserved state.
	fresh := strings.Repeat("2", 32)
	freshRecord := reserve(fresh)
	before = currentWallet()
	n, err = cleanup.ReleaseStaleReserved(ctx, cutoff, 100)
	must(t, err)
	if n != 0 || currentWallet() != before {
		t.Fatal("fresh reservation was released")
	}
	rollback, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	must(t, err)
	var owner, token string
	must(t, rollback.QueryRowContext(ctx, lockActiveReservationOwner, key, user).Scan(&owner, &token))
	locked, err := scan(rollback.QueryRowContext(ctx, "SELECT "+columns+" FROM image_api_reservations WHERE request_id=? FOR UPDATE", fresh))
	must(t, err)
	must(t, cleanup.releaseReservedTx(ctx, rollback, locked, time.Now().UTC()))
	must(t, rollback.Rollback())
	gotFresh, err := cleanup.Get(ctx, fresh)
	must(t, err)
	if gotFresh.State != "reserved" || gotFresh.FreezeID != freshRecord.FreezeID || currentWallet() != before {
		t.Fatal("release rollback changed wallet or reservation")
	}

	// A valid claim racing cleanup has one winner: HOLD or released, never both.
	exec("UPDATE image_api_reservations SET updated_at=? WHERE request_id=?", old, fresh)
	startRace := make(chan struct{})
	claimDone := make(chan error, 1)
	sweepDone := make(chan error, 1)
	var raceClaimed bool
	var raceReleased int
	go func() {
		<-startRace
		var err error
		raceClaimed, err = h.Service.Claim(ctx, fresh)
		claimDone <- err
	}()
	go func() {
		<-startRace
		var err error
		raceReleased, err = cleanup.ReleaseStaleReserved(ctx, cutoff, 100)
		sweepDone <- err
	}()
	close(startRace)
	must(t, <-claimDone)
	must(t, <-sweepDone)
	gotFresh, err = cleanup.Get(ctx, fresh)
	must(t, err)
	switch {
	case raceClaimed && raceReleased == 0 && gotFresh.State == "hold":
		if currentWallet() != before {
			t.Fatal("winning claim changed frozen funds")
		}
	case !raceClaimed && raceReleased == 1 && gotFresh.State == "released":
		if currentWallet().ledgerEntries != before.ledgerEntries+1 || currentWallet().frozen != "0.5000" {
			t.Fatal("winning sweep did not release exactly once")
		}
	default:
		t.Fatalf("claim/sweep race claimed=%v released=%d state=%s", raceClaimed, raceReleased, gotFresh.State)
	}
}
