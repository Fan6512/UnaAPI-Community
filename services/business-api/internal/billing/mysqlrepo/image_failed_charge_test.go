package mysqlrepo_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
	ingestmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/reconciliation"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/imageapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	walletmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet/mysqlrepo"
	"github.com/go-sql-driver/mysql"
)

func TestFailedImageChargeBillAndReconciliationMySQL(t *testing.T) {
	t.Run("isolated_mock", func(t *testing.T) { testFailedImageCharge(t, false) })
	t.Run("commercial_revision", func(t *testing.T) { testFailedImageCharge(t, true) })
}

func testFailedImageCharge(t *testing.T, commercial bool) {
	dsn := os.Getenv("IMG74_MYSQL_DSN")
	if dsn == "" {
		t.Skip("task-owned MySQL required")
	}
	if !commercial {
		t.Setenv("UNA_AB_ISOLATED", "1")
		if !billing.AllowMockImageContract() {
			t.Skip("mock contract requires Linux isolation")
		}
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	admin, err := sql.Open("mysql", dsn)
	check(err)
	defer admin.Close()
	name := fmt.Sprintf("img74_failed_bill_%d", time.Now().UnixNano())
	_, err = admin.Exec("CREATE DATABASE " + name)
	check(err)
	end := strings.LastIndex(dsn, "/")
	query := dsn[strings.Index(dsn, "?"):]
	db, err := sql.Open("mysql", dsn[:end+1]+name+query)
	check(err)
	defer db.Close()
	files, err := filepath.Glob("../../../migrations/*.sql")
	check(err)
	if len(files) == 0 {
		t.Fatal("migrations missing")
	}
	exec := func(q string, args ...any) { t.Helper(); _, e := db.Exec(q, args...); check(e) }
	for _, file := range files {
		raw, e := os.ReadFile(file)
		check(e)
		exec(string(raw))
	}
	exec("INSERT INTO billing_ingest_state(source,overlap_seconds) VALUES('newapi',300)")
	user, key := strings.Repeat("a", 32), strings.Repeat("b", 32)
	exec("INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,?,'fixture','user','active','ready')", user, "failed@example.invalid")
	exec("INSERT INTO wallets(id,user_id,balance,freeze_balance,version) VALUES(?,?,1.0000,0,1)", user, user)
	exec("INSERT INTO api_keys(id,user_id,name,provision_operation_id,newapi_token_id,status) VALUES(?,?,'fixture',?,'77','active')", key, user, key)
	repo := mysqlrepo.New(db)
	service := imageapi.New(db)
	id := strings.Repeat("1", 32)
	at := time.Now().UTC().Truncate(time.Second)
	unit, cost := billing.Price(500000), billing.Price(100000)
	var handler imageapi.Handler
	scope := "isolated_mock"
	if commercial {
		unit, cost = 413259, 221000
		scope = "real"
		handler, err = imageapi.NewCommercialHandler(db, strings.Repeat("s", 32), "v2", strings.Repeat("p", 32), "v1")
		check(err)
		service = handler.Service
	}
	amount, err := billing.CostToWalletAmount(unit)
	check(err)
	const model = "sensenova-u1.5-lite"
	const forkID = "fork-failure-1"
	pricing := billing.ProjectAdminPricing(billing.VersionedModelPricing{Revision: 1, Pricing: billing.ModelPricing{ID: strings.Repeat("c", 32), Model: model, DisplayName: "fixture", Provider: "sensenova", Type: billing.TypeImage, Unit: billing.PerImage, UnitPrice: &unit, CostUnitPrice: &cost, CacheHitRatio: 10000, Status: billing.PricingActive, V1Status: billing.V1Enabled, CreatedAt: at, UpdatedAt: at}})
	pricingJSON, err := json.Marshal(pricing)
	check(err)
	exec("INSERT INTO model_pricing_revisions(id,model,revision,snapshot,reason) VALUES(?,?,1,?,'fixture')", strings.Repeat("d", 32), model, pricingJSON)
	channelID, mappingID, operationID := strings.Repeat("4", 32), strings.Repeat("5", 32), strings.Repeat("6", 32)
	exec("INSERT INTO upstream_channels(id,name,provider,adapter_type,base_url,settings,synced_version) VALUES(?,'fixture','sensenova','openai-compatible','http://127.0.0.1','{}',1)", channelID)
	exec("INSERT INTO channel_mappings(id,model,channel_id,channel_name,newapi_channel_id,upstream_model,synced_version) VALUES(?,?,?,'fixture',7,?,1)", mappingID, model, channelID, model)
	exec("INSERT INTO channel_mirror_state(channel_id,classification,remote_channel_id) VALUES(?,'ready',7)", channelID)
	fixed := billing.FixedImageSnapshot{
		PricingID: pricing.ID, Revision: 1, Supplier: pricing.Provider, Model: model, MappingID: mappingID,
		MappingVersion: 1, ChannelID: 7, CostRatio: 10000, UpstreamModel: model,
		UnitPrice: unit, ProcurementPrice: cost, PublishedAt: at.Add(-time.Minute),
		Contract: billing.FixedImageContract{Version: 1, State: "confirmed", Scope: scope, Supplier: pricing.Provider, UpstreamModel: model,
			ChannelID: channelID, BaseURL: "http://127.0.0.1", CredentialFingerprint: strings.Repeat("a", 64), Currency: "CNY", Unit: billing.PerImage,
			Operation: "generation", Size: "NOT_APPLICABLE", AllAllowedSizesConfirmed: true, PriceSource: "fixture", RulesSource: "fixture",
			ContractVersion: "fixture-v1", EffectiveFrom: at.Add(-time.Hour), SuccessRule: "final_output", ZeroOutputRule: "hold",
			FailureRule: "hold", TimeoutRule: "hold", PartialRule: "hold", InputImageRule: "NOT_APPLICABLE"},
	}
	enabled := true
	executionJSON, err := json.Marshal(billing.MirrorExecutionSnapshot{Version: 1, GateOperationID: operationID, Pricing: pricing, MappingID: mappingID, MappingVersion: 1,
		UpstreamModel: model, CostRatio: "1.0000", GateGeneration: 1, Accepting: true, MappingEnabled: &enabled, FixedImage: &fixed})
	check(err)
	exec("INSERT INTO channel_mirror_operations(id,channel_id,mapping_id,mapping_version,channel_version,request_fingerprint,request_envelope,status,remote_channel_id,confirmed_at,execution_snapshot) VALUES(?,?,?,1,1,REPEAT('1',64),'{}','applied',7,UTC_TIMESTAMP(6),?)", operationID, channelID, mappingID, executionJSON)
	if commercial {
		exec("INSERT INTO model_pricing(id,model,display_name,provider,type,pricing_unit,unit_price,cost_unit_price,v1_status) VALUES(?,?,?,'sensenova','image','per_image',?,?,'enabled')", pricing.ID, model, model, unit.String(), cost.String())
		exec("INSERT INTO channel_credentials(channel_id,secret_envelope,secret_kek_version,secret_fingerprint) VALUES(?,'{}','v1',?)", channelID, strings.Repeat("b", 64))
		exec("UPDATE channel_mappings SET confirmed_mirror_operation_id=? WHERE id=?", operationID, mappingID)
		if _, e := service.ReservePriced(ctx, user, key, id, strings.Repeat("c", 64), pricing); !errors.Is(e, imageapi.ErrValidation) {
			t.Fatalf("unconfirmed credential entered commercial mode: %v", e)
		}
		exec("UPDATE channel_credentials SET secret_fingerprint=? WHERE channel_id=?", fixed.Contract.CredentialFingerprint, channelID)
	}
	reservation, err := service.ReservePriced(ctx, user, key, id, strings.Repeat("c", 64), pricing)
	check(err)
	if reservation.SaleAmount != amount || (reservation.Fixed != nil) != commercial {
		t.Fatalf("incorrect frozen contract: %+v", reservation)
	}
	_, err = service.Claim(ctx, id)
	check(err)
	check(service.BindFork(ctx, id, forkID))
	remote := uint64(7)
	raw := ingest.RawRow{ID: "fixture-failed-log", CreatedAt: at.Add(time.Second), TokenID: "77", UpstreamModel: model, PublicModel: model, RequestID: forkID, ChannelID: &remote,
		RequestPath: "/v1/images/generations", Status: billing.RequestFailed, IdentityRequired: true,
		RequestPriceIdentity: &billing.RequestPriceIdentity{Version: 1, RequestID: forkID, AcceptedAt: at, PublicModel: model, PricingID: pricing.ID, PricingRevision: 1, AcceptanceOperationID: operationID, GateGeneration: 1},
		ExecutionIdentity:    &billing.ExecutionIdentity{OperationID: operationID, MappingID: mappingID, MappingVersion: 1},
		ImageFacts:           &billing.ImageFacts{Version: 1, Operation: "generation", RequestedCount: 1, Source: "none", State: "missing", Submission: "responded", Reason: "upstream_error"}}
	parsed, err := ingest.ParseLogRow(raw)
	check(err)
	ingester := ingestmysql.New(db)
	attribution := ingest.Attribution{UserID: user, APIKeyID: key}
	if _, err = ingester.ResolvePricedRequest(ctx, parsed, attribution); !errors.Is(err, ingest.ErrPricingMissing) {
		t.Fatalf("unconfirmed failure escaped hold: %v", err)
	}
	for i := 0; i < 2; i++ {
		_, err = service.Resolve(ctx, id, id, true)
		check(err)
	}
	usage, err := repo.ListSelfUsage(ctx, user, 10, nil)
	check(err)
	if len(usage) != 1 || usage[0].ID != id || usage[0].Status != billing.RequestFailed || !usage[0].IsBilled || usage[0].Cost != unit.String() || usage[0].ChargedAmount == nil || *usage[0].ChargedAmount != amount.String() {
		t.Fatalf("failed charge bill=%+v", usage)
	}
	other, err := repo.ListSelfUsage(ctx, strings.Repeat("f", 32), 10, nil)
	check(err)
	if len(other) != 0 {
		t.Fatal("other user's bill disclosed")
	}
	// Cursor pagination spans both the log-backed and reservation-backed rows.
	second := strings.Repeat("2", 32)
	const requestBody = `{"model":"sensenova-u1.5-lite","prompt":"fixture","n":1}`
	hash := sha256.Sum256([]byte(requestBody))
	_, err = service.ReservePriced(ctx, user, key, second, hex.EncodeToString(hash[:]), pricing)
	check(err)
	_, err = service.Claim(ctx, second)
	check(err)
	if commercial {
		success := raw
		success.ID, success.RequestID, success.Status = "fixture-success-log", "fork-success-2", billing.RequestSuccess
		identity := *raw.RequestPriceIdentity
		identity.RequestID = success.RequestID
		success.RequestPriceIdentity = &identity
		one := int64(1)
		success.ImageFacts = &billing.ImageFacts{Version: 1, Operation: "generation", RequestedCount: 1, SubmittedCount: &one,
			ObservedItems: &one, OutputCount: &one, Source: "response_data", State: "complete", Submission: "responded"}
		check(service.BindFork(ctx, second, success.RequestID))
		check(service.SavePendingResult(ctx, second, json.RawMessage(`{"created":1,"data":[{"url":"https://image.example.invalid/result.png"}]}`)))
		successParsed, e := ingest.ParseLogRow(success)
		check(e)
		successLog, e := ingester.ResolvePricedRequest(ctx, successParsed, attribution)
		check(e)
		_, e = ingester.StoreResolved(ctx, successLog, time.Now().UTC())
		check(e)
		wallets, e := wallet.NewService(walletmysql.New(db))
		check(e)
		settler, e := billing.NewSettlement(repo, wallets)
		check(e)
		for i := 0; i < 2; i++ {
			result, e := settler.Settle(ctx, successLog)
			check(e)
			if successLog.ImageCount == nil || *successLog.ImageCount != one ||
				result.Charged != amount || result.Transaction.TransactionNo != "image-resolve:"+second ||
				result.WalletIdempotent != (i != 0) {
				t.Fatalf("successful image did not settle from the original freeze: %+v", result)
			}
		}
		_, e = service.ReservePriced(ctx, user, key, strings.Repeat("3", 32), strings.Repeat("e", 64), pricing)
		if !errors.Is(e, wallet.ErrInsufficientBalance) {
			t.Fatalf("insufficient commercial balance entered reservation: %v", e)
		}
		rawKey := "sk-una-" + strings.Repeat("k", 48)
		mac := hmac.New(sha256.New, []byte(strings.Repeat("p", 32)))
		_, _ = mac.Write([]byte(rawKey))
		exec("UPDATE api_keys SET key_hash_lookup=?,hmac_version='v1' WHERE id=?", hex.EncodeToString(mac.Sum(nil)), key)
		for _, replay := range []struct {
			id, key string
			status  int
		}{
			{second, rawKey, http.StatusOK},
			{second, rawKey + "x", http.StatusUnauthorized},
			{strings.Repeat("3", 32), rawKey, http.StatusPaymentRequired},
		} {
			req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(requestBody))
			req.Header.Set("Authorization", "Bearer "+replay.key)
			req.Header.Set("Idempotency-Key", replay.id)
			req.Header.Set("X-Una-Image-Replay-Only", "1")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, req)
			if response.Code != replay.status || replay.status == http.StatusOK && !strings.Contains(response.Body.String(), "result.png") {
				t.Fatalf("commercial replay returned %d, want %d", response.Code, replay.status)
			}
		}

		t.Run("paused_serving", func(t *testing.T) {
			// Leave the confirmed mapping/revision intact to exercise both Business guards.
			paused := handler
			paused.Provider = nil // Any attempted submission fails the test without network access.
			exec("UPDATE model_pricing SET serving=FALSE WHERE id=?", pricing.ID)
			defer exec("UPDATE model_pricing SET serving=TRUE WHERE id=?", pricing.ID)
			newID := strings.Repeat("3", 32)
			if _, err := service.ReservePriced(ctx, user, key, newID, hex.EncodeToString(hash[:]), pricing); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("transaction accepted paused pricing: %v", err)
			}
			for _, tc := range []struct {
				id, body string
				status   int
			}{
				{newID, requestBody, http.StatusServiceUnavailable},
				{newID, strings.Replace(requestBody, model, "sensenova-u1.5-fast", 1), http.StatusServiceUnavailable},
				{second, requestBody, http.StatusOK},
			} {
				req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(tc.body))
				req.Header.Set("Authorization", "Bearer "+rawKey)
				req.Header.Set("Idempotency-Key", tc.id)
				response := httptest.NewRecorder()
				paused.ServeHTTP(response, req)
				if response.Code != tc.status || tc.status == http.StatusOK && !strings.Contains(response.Body.String(), "result.png") {
					t.Fatalf("Serving=false returned %d, want %d", response.Code, tc.status)
				}
			}
			var reservations, freezes int
			check(db.QueryRow("SELECT COUNT(*) FROM image_api_reservations WHERE user_id=?", user).Scan(&reservations))
			check(db.QueryRow("SELECT COUNT(*) FROM transactions WHERE user_id=? AND type='freeze'", user).Scan(&freezes))
			if reservations != 2 || freezes != 2 {
				t.Fatalf("pause or replay created writes: reservations=%d freezes=%d", reservations, freezes)
			}
		})
		currentKey := "sk-una-" + strings.Repeat("n", 48)
		currentID := strings.Repeat("a", 32)
		mac = hmac.New(sha256.New, []byte(strings.Repeat("s", 32)))
		_, _ = mac.Write([]byte(currentKey))
		exec("INSERT INTO api_keys(id,user_id,name,provision_operation_id,newapi_token_id,status,key_hash_lookup,hmac_version) VALUES(?,?,'current',?,'78','active',?,'v2')", currentID, user, currentID, hex.EncodeToString(mac.Sum(nil)))
		authenticate := func(rawKey string) (string, string, error) {
			req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
			req.Header.Set("Authorization", "Bearer "+rawKey)
			req.Header.Set("X-Una-User-ID", strings.Repeat("9", 32))
			req.Header.Set("X-Una-API-Key-ID", key)
			return handler.Authenticate(req)
		}
		if gotUser, gotKey, err := authenticate(currentKey); err != nil || gotUser != user || gotKey != currentID {
			t.Fatalf("v2 identity mismatch: %v", err)
		}
		if _, gotKey, err := authenticate(rawKey); err != nil || gotKey != key {
			t.Fatalf("v1 identity mismatch: %v", err)
		}
		exec("UPDATE api_keys SET status='revoked',revoked_at=UTC_TIMESTAMP(6) WHERE id=?", currentID)
		if _, _, err := authenticate(currentKey); err == nil {
			t.Fatal("revoked key authenticated")
		}
	}
	if !commercial {
		_, err = service.Resolve(ctx, second, second, true)
		check(err)
	}
	page, err := repo.ListSelfUsage(ctx, user, 1, nil)
	check(err)
	next, err := repo.ListSelfUsage(ctx, user, 1, &billing.LogCursor{CreatedAt: page[0].CreatedAt, ID: page[0].ID})
	check(err)
	if len(page) != 1 || len(next) != 1 || page[0].ID == next[0].ID {
		t.Fatal("failed bill cursor skipped or duplicated")
	}
	findings, err := repo.LocalFindings(ctx, time.Now().Add(-time.Hour), 100)
	check(err)
	if len(findings) != 0 {
		t.Fatalf("valid failed charge findings=%+v", findings)
	}
	// A missing terminal consume and a wrong consume amount must remain visible.
	exec("UPDATE transactions SET amount=-0.4000 WHERE transaction_no=?", "image-resolve:"+id)
	findings, err = repo.LocalFindings(ctx, time.Now().Add(-time.Hour), 100)
	check(err)
	if len(findings) == 0 {
		t.Fatal("wrong failed charge amount invisible")
	}
	exec("UPDATE transactions SET amount=? WHERE transaction_no=?", (-amount).String(), "image-resolve:"+id)
	exec("UPDATE transactions SET transaction_no=? WHERE transaction_no=?", "fixture-missing-consume", "image-resolve:"+id)
	findings, err = repo.LocalFindings(ctx, time.Now().Add(-time.Hour), 100)
	check(err)
	if len(findings) == 0 {
		t.Fatal("missing failed charge consume invisible")
	}
	exec("UPDATE transactions SET transaction_no=?,type='adjust' WHERE transaction_no=?", "image-resolve:"+strings.Repeat("9", 32), "fixture-missing-consume")
	findings, err = repo.LocalFindings(ctx, time.Now().Add(-time.Hour), 100)
	check(err)
	orphanFound := false
	for _, item := range findings {
		if item.Code == "orphan_image_reservation_wallet_transaction" {
			orphanFound = true
		}
	}
	if !orphanFound {
		t.Fatal("wrong-type orphan resolution invisible")
	}
	exec("UPDATE transactions SET transaction_no='fixture-missing-consume',type='consume' WHERE transaction_no=?", "image-resolve:"+strings.Repeat("9", 32))
	exec("UPDATE transactions SET transaction_no=? WHERE transaction_no=?", "image-resolve:"+id, "fixture-missing-consume")
	lateLog, err := ingester.ResolvePricedRequest(ctx, parsed, attribution)
	check(err)
	_, err = ingester.StoreResolved(ctx, lateLog, time.Now().UTC())
	check(err)
	if lateLog.Status != billing.RequestFailed || lateLog.ImageCount == nil || *lateLog.ImageCount != 0 {
		t.Fatal("charged failure must preserve failed delivery and zero images")
	}
	usage, err = repo.ListSelfUsage(ctx, user, 10, nil)
	check(err)
	if len(usage) != 2 {
		t.Fatal("late log duplicated failed charge")
	}
	for _, item := range usage {
		if !item.IsBilled || item.ChargedAmount == nil || *item.ChargedAmount != amount.String() {
			t.Fatal("late pending log hid actual charge")
		}
	}
	ledger := walletmysql.New(db)
	wallets, err := wallet.NewService(ledger)
	check(err)
	settlement, err := billing.NewSettlement(repo, wallets)
	check(err)
	original, err := ledger.TransactionByNo(ctx, "image-resolve:"+id)
	check(err)
	if original.RelatedLogID != nil {
		t.Fatal("fixture already had a log association")
	}
	exec(`CREATE TRIGGER late_image_mark_billed_failure BEFORE UPDATE ON request_logs FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fixture mark billed failure'`)
	if _, err = settlement.Settle(ctx, lateLog); err == nil || !strings.Contains(err.Error(), "fixture mark billed failure") {
		t.Fatalf("expected mark billed failure, got %v", err)
	}
	exec("DROP TRIGGER late_image_mark_billed_failure")
	for i := 0; i < 2; i++ {
		result, err := settlement.Settle(ctx, lateLog)
		check(err)
		if !result.WalletIdempotent || result.Transaction.ID != original.ID || result.Transaction.RelatedLogID == nil || *result.Transaction.RelatedLogID != lateLog.ID || result.Charged != amount {
			t.Fatalf("original transaction not recovered: %+v", result)
		}
	}
	stored, err := repo.GetAdminRequest(ctx, raw.ID)
	check(err)
	if !stored.IsBilled || stored.Status != billing.RequestFailed {
		t.Fatal("settlement did not preserve billed failure")
	}
	conflictingLog := lateLog
	conflictingLog.ID = strings.Repeat("8", 32)
	if _, err = settlement.Settle(ctx, conflictingLog); !errors.Is(err, billing.ErrSettlementInvalidFact) {
		t.Fatalf("original debit accepted a second association: %v", err)
	}
	var debitCount int
	var debitTotal string
	check(db.QueryRow("SELECT COUNT(*),CAST(-SUM(amount) AS CHAR) FROM transactions WHERE user_id=? AND type='consume'", user).Scan(&debitCount, &debitTotal))
	if want := (2 * amount).String(); debitTotal != want || commercial && (debitTotal != "0.8266" || unit.String() != "0.413259") {
		t.Fatalf("Wallet total got %s want %s", debitTotal, want)
	}
	if debitCount != 2 {
		t.Fatalf("late log added wallet debits: %d", debitCount)
	}
	usage, err = repo.ListSelfUsage(ctx, user, 10, nil)
	check(err)
	if len(usage) != 2 {
		t.Fatalf("log/reservation double bill rows=%d", len(usage))
	}
	findings, err = repo.LocalFindings(ctx, time.Now().Add(-time.Hour), 100)
	check(err)
	if len(findings) != 0 {
		t.Fatalf("linked failed bill findings=%+v", findings)
	}
	if commercial {
		cutoff := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
		staleReserved, staleHold, recent := strings.Repeat("4", 32), strings.Repeat("5", 32), strings.Repeat("6", 32)
		for i, rid := range []string{staleReserved, staleHold, recent} {
			state, age := "reserved", cutoff.Add(-time.Second)
			if i == 1 {
				state = "hold"
			}
			if i == 2 {
				age = cutoff
			}
			exec("INSERT INTO image_api_reservations(request_id,user_id,api_key_id,token_id,body_digest,state,created_at,updated_at) VALUES(?,?,?,'77',REPEAT('d',64),?,?,?)", rid, user, key, state, cutoff.Add(-2*time.Hour), age)
		}
		for _, mutation := range []struct{ sql, id string }{
			{"UPDATE image_api_reservations SET sale_amount=0.4900 WHERE request_id=?", staleReserved},
			{"UPDATE image_api_reservations SET procurement_amount=0.1100 WHERE request_id=?", staleHold},
			{"UPDATE image_api_reservations SET fixed_image=JSON_OBJECT() WHERE request_id=?", id},
		} {
			_, e := db.Exec(mutation.sql, mutation.id)
			var mysqlErr *mysql.MySQLError
			if !errors.As(e, &mysqlErr) || mysqlErr.Number != 3819 {
				t.Fatalf("expected check constraint rejection: %v", e)
			}
		}
		findings, err = repo.LocalFindings(ctx, cutoff, 100)
		check(err)
		seen := map[string]string{}
		for _, finding := range findings {
			if finding.Code == "image_reservation_stalled" && finding.Severity == reconciliation.SeverityWarning {
				state, _ := finding.Detail["state"].(string)
				seen[finding.ResourceID] = state
			}
		}
		if len(seen) != 2 || seen[staleReserved] != "reserved" || seen[staleHold] != "hold" {
			t.Fatalf("unexpected stale findings: %+v", seen)
		}
		exec("UPDATE image_api_reservations SET updated_at=UTC_TIMESTAMP(6) WHERE request_id IN (?,?)", staleReserved, staleHold)
	}
	otherUser := strings.Repeat("f", 32)
	exec("INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,'other@example.invalid','fixture','user','active','ready')", otherUser)
	for _, damage := range []struct {
		apply, restore string
		args           []any
	}{
		{"UPDATE transactions SET type='adjust' WHERE transaction_no=?", "UPDATE transactions SET type='consume' WHERE transaction_no=?", []any{"image-resolve:" + id}},
		{"UPDATE transactions SET related_transaction_id=NULL WHERE transaction_no=?", "UPDATE transactions SET related_transaction_id=(SELECT freeze_id FROM image_api_reservations WHERE request_id='" + id + "') WHERE transaction_no=?", []any{"image-resolve:" + id}},
	} {
		exec(damage.apply, damage.args...)
		findings, err = repo.LocalFindings(ctx, time.Now().Add(-time.Hour), 100)
		check(err)
		if len(findings) == 0 {
			t.Fatal("wrong type or original freeze link invisible")
		}
		exec(damage.restore, damage.args...)
	}
	exec("UPDATE transactions SET user_id=? WHERE transaction_no=?", otherUser, "image-resolve:"+id)
	findings, err = repo.LocalFindings(ctx, time.Now().Add(-time.Hour), 100)
	check(err)
	if len(findings) == 0 {
		t.Fatal("wrong charged user invisible")
	}
}
