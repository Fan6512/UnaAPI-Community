// Package imageapi owns the Wallet reservation for direct image requests.
package imageapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	walletmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet/mysqlrepo"
	_ "time/tzdata"
)

var ErrConflict = errors.New("image reservation identity or terminal fact conflict")
var ErrValidation = errors.New("invalid image reservation")

type Record struct {
	RequestID, UserID, KeyID, BodyDigest, State, FreezeID, ProviderRequestID string
	Model                                                                    string
	Sources                                                                  wallet.SourceAmounts
	SaleAmount                                                               wallet.Amount
	Fixed                                                                    *billing.FixedImageSnapshot
	CreatedAt                                                                time.Time
	Result                                                                   json.RawMessage
	TokenID, ForkRequestID                                                   string
	FrozenPricing                                                            *billing.AdminPricingView
	Idempotent                                                               bool
}

type Service struct {
	db         *sql.DB
	commercial bool
	wallet     *walletmysql.Repository
}

func (r Record) MatchesFailureDebit(t wallet.Transaction) bool {
	return r.State == "charged" && len(r.Result) == 0 && r.FreezeID != "" &&
		t.UserID == r.UserID && t.TransactionNo == "image-resolve:"+r.RequestID &&
		t.Type == wallet.TransactionConsume && t.BalanceScope == wallet.ScopeFrozen &&
		r.SaleAmount > 0 && t.Amount == -r.SaleAmount && t.Sources == r.Sources &&
		t.RelatedTransactionID != nil && *t.RelatedTransactionID == r.FreezeID
}

func New(db *sql.DB) *Service { return &Service{db: db, wallet: walletmysql.New(db)} }

func validHex(value string, size int) bool {
	if len(value) != size {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

const columns = "request_id,user_id,api_key_id,body_digest,model,state,COALESCE(freeze_id,''),COALESCE(sources,JSON_OBJECT()),COALESCE(provider_request_id,''),created_at,result_json,token_id,COALESCE(fork_request_id,''),frozen_pricing,CAST(sale_amount AS CHAR),fixed_image"
const lockActiveReservationOwner = "SELECT k.user_id,COALESCE(k.newapi_token_id,'') FROM api_keys k JOIN users u ON u.id=k.user_id WHERE k.id=? AND k.user_id=? AND k.status='active' AND k.revoked_at IS NULL AND u.status='active' FOR UPDATE"

type scanner interface{ Scan(...any) error }

func scan(row scanner) (Record, error) {
	var r Record
	var raw, rawResult, rawPricing, rawFixed []byte
	var sale string
	err := row.Scan(&r.RequestID, &r.UserID, &r.KeyID, &r.BodyDigest, &r.Model, &r.State, &r.FreezeID, &raw, &r.ProviderRequestID, &r.CreatedAt, &rawResult, &r.TokenID, &r.ForkRequestID, &rawPricing, &sale, &rawFixed)
	if err != nil {
		return r, err
	}
	r.SaleAmount, err = wallet.ParseAmount(sale)
	if err != nil {
		return r, err
	}
	if len(rawFixed) > 0 {
		if err = json.Unmarshal(rawFixed, &r.Fixed); err != nil {
			return r, err
		}
	}
	r.Result = append(json.RawMessage(nil), rawResult...)
	if len(rawPricing) > 0 {
		if err = json.Unmarshal(rawPricing, &r.FrozenPricing); err != nil {
			return r, err
		}
	}
	err = json.Unmarshal(raw, &r.Sources)
	return r, err
}
func (s *Service) Get(ctx context.Context, id string) (Record, error) {
	return scan(s.db.QueryRowContext(ctx, "SELECT "+columns+" FROM image_api_reservations WHERE request_id=?", id))
}

func (s *Service) GetByFork(ctx context.Context, id string) (Record, error) {
	return scan(s.db.QueryRowContext(ctx, "SELECT "+columns+" FROM image_api_reservations WHERE fork_request_id=?", id))
}

func (s *Service) BindFork(ctx context.Context, id, forkID string) error {
	if !validHex(id, 32) || forkID == "" || len(forkID) > 100 || strings.TrimSpace(forkID) != forkID {
		return ErrValidation
	}
	for _, c := range forkID {
		if c < 33 || c > 126 {
			return ErrValidation
		}
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r, err := scan(tx.QueryRowContext(ctx, "SELECT "+columns+" FROM image_api_reservations WHERE request_id=? FOR UPDATE", id))
	if err != nil {
		return err
	}
	if r.ForkRequestID == forkID {
		return tx.Commit()
	}
	if r.State != "hold" || r.ForkRequestID != "" || r.TokenID == "" || r.FrozenPricing == nil {
		return ErrConflict
	}
	var token string
	if err = tx.QueryRowContext(ctx, "SELECT newapi_token_id FROM api_keys WHERE id=? AND user_id=?", r.KeyID, r.UserID).Scan(&token); err != nil {
		return err
	}
	if token != r.TokenID {
		return ErrConflict
	}
	_, err = tx.ExecContext(ctx, "UPDATE image_api_reservations SET fork_request_id=?,updated_at=? WHERE request_id=?", forkID, time.Now().UTC(), id)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// SavePendingResult preserves deliverable output while log ingestion remains the
// sole funding resolver for an integrated Fork request.
func (s *Service) SavePendingResult(ctx context.Context, id string, result json.RawMessage) error {
	if !validHex(id, 32) || !json.Valid(result) {
		return ErrValidation
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r, err := scan(tx.QueryRowContext(ctx, "SELECT "+columns+" FROM image_api_reservations WHERE request_id=? FOR UPDATE", id))
	if err != nil {
		return err
	}
	if len(r.Result) > 0 {
		var before, after any
		if json.Unmarshal(r.Result, &before) != nil || json.Unmarshal(result, &after) != nil || !reflect.DeepEqual(before, after) {
			return ErrConflict
		}
		return tx.Commit()
	}
	if (r.State != "hold" && r.State != "charged") || r.ForkRequestID == "" {
		return ErrConflict
	}
	_, err = tx.ExecContext(ctx, "UPDATE image_api_reservations SET result_json=?,updated_at=? WHERE request_id=?", []byte(result), time.Now().UTC(), id)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// Reserve persists request identity and the Wallet freeze in one SQL transaction.
func (s *Service) Reserve(ctx context.Context, user, key, id, digest, model string) (Record, error) {
	return s.reserve(ctx, user, key, id, digest, model, nil, imageInput{})
}

func (s *Service) ReservePriced(ctx context.Context, user, key, id, digest string, pricing billing.AdminPricingView) (Record, error) {
	return s.reserve(ctx, user, key, id, digest, pricing.Model, &pricing, imageInput{})
}

func (s *Service) reserve(ctx context.Context, user, key, id, digest, model string, pricing *billing.AdminPricingView, input imageInput) (Record, error) {
	if !validHex(user, 32) || !validHex(key, 32) || !validHex(id, 32) || !validHex(digest, 64) || model == "" || len(model) > 100 || strings.TrimSpace(model) != model {
		return Record{}, ErrValidation
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return Record{}, err
	}
	defer tx.Rollback()
	var owner, tokenID string
	err = tx.QueryRowContext(ctx, lockActiveReservationOwner, key, user).Scan(&owner, &tokenID)
	if err != nil {
		return Record{}, err
	}
	existing, findErr := scan(tx.QueryRowContext(ctx, "SELECT "+columns+" FROM image_api_reservations WHERE request_id=? FOR UPDATE", id))
	if findErr == nil {
		if existing.UserID != user || existing.KeyID != key || existing.BodyDigest != digest || existing.Model != model || existing.TokenID != tokenID || (pricing != nil && existing.FrozenPricing == nil) || (existing.Fixed != nil) != s.commercial {
			return Record{}, ErrConflict
		}
		return existing, tx.Commit()
	}
	if !errors.Is(findErr, sql.ErrNoRows) {
		return Record{}, findErr
	}
	now := time.Now().UTC()
	var pricingJSON, fixedJSON any
	sale, procurement := wallet.Amount(5000), wallet.Amount(1000)
	priceVersion := "fixture:image-api-v1"
	if s.commercial && pricing == nil {
		return Record{}, ErrValidation
	}
	if pricing != nil {
		encoded, e := json.Marshal(pricing)
		if e != nil {
			return Record{}, e
		}
		candidate, e := billing.PricingFromRevision(encoded)
		if e != nil || pricing.Revision == 0 || pricing.Type != billing.TypeImage || pricing.Unit != billing.PerImage || candidate.Pricing.UnitPrice == nil || candidate.Pricing.CostUnitPrice == nil || pricing.SalesPolicy != nil || tokenID == "" {
			return Record{}, ErrValidation
		}
		if !s.commercial && (*candidate.Pricing.UnitPrice != 500000 || *candidate.Pricing.CostUnitPrice != 100000) {
			return Record{}, ErrValidation
		}
		var authoritative []byte
		if e = tx.QueryRowContext(ctx, "SELECT snapshot FROM model_pricing_revisions WHERE model=BINARY ? AND revision=?", pricing.Model, pricing.Revision).Scan(&authoritative); e != nil {
			return Record{}, e
		}
		stored, e := billing.PricingFromRevision(authoritative)
		if e != nil || !reflect.DeepEqual(candidate, stored) {
			return Record{}, ErrConflict
		}
		if s.commercial {
			fixed, e := commercialContract(ctx, tx, candidate, now, input)
			if e != nil {
				return Record{}, e
			}
			if fixed.Execution != nil {
				digest := sha256.Sum256(input.normalized(fixed.Execution.Size))
				fixed.ParametersDigest = hex.EncodeToString(digest[:])
			}
			sale, e = billing.CostToWalletAmount(fixed.UnitPrice)
			if e != nil || sale <= 0 {
				return Record{}, ErrValidation
			}
			upstream := fixed.ProcurementPrice
			if fixed.Execution != nil {
				_, upstream, _, e = fixed.Amounts(1)
				if e != nil {
					return Record{}, ErrValidation
				}
			}
			procurement, e = billing.CostToWalletAmount(upstream)
			if e != nil {
				return Record{}, e
			}
			fixedJSON, e = json.Marshal(fixed)
			if e != nil {
				return Record{}, e
			}
			priceVersion = strconv.FormatUint(pricing.Revision, 10)
		}
		pricingJSON = encoded
		if _, e = tx.ExecContext(ctx, "INSERT INTO image_api_key_owners(api_key_id) VALUES(?) ON DUPLICATE KEY UPDATE api_key_id=api_key_id", key); e != nil {
			return Record{}, e
		}
	}
	// The duplicate is locked, then checked against all immutable identity inputs.
	_, err = tx.ExecContext(ctx, `INSERT INTO image_api_reservations(request_id,user_id,api_key_id,body_digest,model,token_id,frozen_pricing,fixed_image,sale_amount,procurement_amount,price_version,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?) ON DUPLICATE KEY UPDATE request_id=request_id`, id, user, key, digest, model, tokenID, pricingJSON, fixedJSON, sale.String(), procurement.String(), priceVersion, now, now)
	if err != nil {
		return Record{}, err
	}
	r, err := scan(tx.QueryRowContext(ctx, "SELECT "+columns+" FROM image_api_reservations WHERE request_id=? FOR UPDATE", id))
	if err != nil {
		return r, err
	}
	if r.UserID != user || r.KeyID != key || r.BodyDigest != digest || r.Model != model || r.TokenID != tokenID || (pricing != nil && r.FrozenPricing == nil) || (r.Fixed != nil) != s.commercial {
		return Record{}, ErrConflict
	}
	if r.FreezeID != "" {
		return r, tx.Commit()
	}
	m, err := mutation(wallet.WriteCommand{UserID: user, TransactionNo: "image-freeze:" + id, Type: wallet.TransactionFreeze, Amount: sale}, now)
	if err != nil {
		return Record{}, err
	}
	result, err := s.wallet.ApplyMutationTx(ctx, tx, m)
	if err != nil {
		return Record{}, err
	}
	r.FreezeID = result.Transaction.ID
	r.Sources = result.Transaction.Sources
	raw, err := json.Marshal(r.Sources)
	if err != nil {
		return Record{}, err
	}
	_, err = tx.ExecContext(ctx, "UPDATE image_api_reservations SET freeze_id=?,sources=? WHERE request_id=?", r.FreezeID, raw, id)
	if err != nil {
		return Record{}, err
	}
	return r, tx.Commit()
}

// Claim commits HOLD before submitting a non-idempotent upstream POST. A crash
// after this point requires reconciliation, never an automatic resubmission.
func (s *Service) Claim(ctx context.Context, id string) (bool, error) {
	if s.commercial {
		return s.claimCommercial(ctx, id)
	}
	result, err := s.db.ExecContext(ctx, "UPDATE image_api_reservations SET state='hold',updated_at=? WHERE request_id=? AND state='reserved' AND freeze_id IS NOT NULL", time.Now().UTC(), id)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

// A commercial request that is still reserved has not yet been forwarded.
// Before the irreversible reserved->HOLD claim, verify the current admitted
// routing identity under the same transaction. A withdrawn channel/profile
// must not cause a new upstream submission using an old frozen snapshot.
// Requests already in HOLD or terminal states are never submitted again.
// A definite, non-executable business rejection releases the original freeze
// once (CAS reserved->released, unique image-resolve transaction number) so an
// unsubmitted reservation cannot strand funds. Transient database errors are
// returned as-is and never release; HOLD, submitted or output-bearing records
// are never auto-unfrozen here.
func (s *Service) claimCommercial(ctx context.Context, id string) (bool, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var state, user, key string
	err = tx.QueryRowContext(ctx, "SELECT state,user_id,api_key_id FROM image_api_reservations WHERE request_id=?", id).
		Scan(&state, &user, &key)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if state != "reserved" {
		return false, tx.Commit()
	}
	// InnoDB can check the user foreign key when changing the state index.
	// Lock the owner before the reservation, as Reserve does. A revoked owner
	// is a definite rejection, not a transient error.
	var owner, tokenID string
	ownerErr := tx.QueryRowContext(ctx, lockActiveReservationOwner, key, user).Scan(&owner, &tokenID)
	if ownerErr != nil && !errors.Is(ownerErr, sql.ErrNoRows) {
		return false, ownerErr
	}
	r, err := scan(tx.QueryRowContext(ctx, "SELECT "+columns+" FROM image_api_reservations WHERE request_id=? FOR UPDATE", id))
	if err != nil {
		return false, err
	}
	if r.State != "reserved" || r.FreezeID == "" {
		return false, tx.Commit()
	}
	if r.UserID != user || r.KeyID != key || r.ForkRequestID != "" || r.ProviderRequestID != "" || len(r.Result) > 0 {
		return false, ErrConflict
	}
	now := time.Now().UTC()
	release := func() (bool, error) {
		if err := s.releaseReservedTx(ctx, tx, r, now); err != nil {
			return false, err
		}
		return false, tx.Commit()
	}
	if ownerErr != nil || r.TokenID != tokenID || tokenID == "" {
		return release()
	}
	if r.Fixed == nil || r.Fixed.MappingID == "" || r.Fixed.MappingVersion == 0 || r.Fixed.Contract.ChannelID == "" {
		return false, ErrValidation
	}
	fixed := *r.Fixed
	if fixed.Contract.ValidateAcceptedAt(now) != nil {
		return release()
	}

	// Admission writers lock model -> channel -> mapping. A locking join may
	// acquire the mapping first and deadlock with a concurrent withdrawal.
	var pricingID, model, pricingStatus, v1Status string
	var revision uint64
	var serving bool
	err = tx.QueryRowContext(ctx, "SELECT id,model,revision,status,v1_status,serving FROM model_pricing WHERE model=? FOR SHARE", fixed.Model).
		Scan(&pricingID, &model, &revision, &pricingStatus, &v1Status, &serving)
	if errors.Is(err, sql.ErrNoRows) {
		return release()
	}
	if err != nil {
		return false, err
	}
	if pricingID != fixed.PricingID || model != fixed.Model || revision != fixed.Revision ||
		pricingStatus != "active" || v1Status != string(billing.V1Enabled) || !serving {
		return release()
	}
	var channelStatus, channelProvider, channelBase string
	var channelDesired uint64
	var channelSynced sql.NullInt64
	err = tx.QueryRowContext(ctx, "SELECT status,provider,base_url,desired_version,synced_version FROM upstream_channels WHERE id=? FOR SHARE", fixed.Contract.ChannelID).
		Scan(&channelStatus, &channelProvider, &channelBase, &channelDesired, &channelSynced)
	if errors.Is(err, sql.ErrNoRows) {
		return release()
	}
	if err != nil {
		return false, err
	}
	if channelStatus != "active" || !channelSynced.Valid || uint64(channelSynced.Int64) != channelDesired ||
		channelProvider != fixed.Supplier || channelBase != fixed.Contract.BaseURL {
		return release()
	}
	var fingerprint string
	err = tx.QueryRowContext(ctx, "SELECT secret_fingerprint FROM channel_credentials WHERE channel_id=? FOR SHARE", fixed.Contract.ChannelID).Scan(&fingerprint)
	if errors.Is(err, sql.ErrNoRows) {
		return release()
	}
	if err != nil {
		return false, err
	}
	if fingerprint != fixed.Contract.CredentialFingerprint {
		return release()
	}

	var evidence []byte
	var mappingStatus, channelID, upstream, confirmedOperation string
	var mappingVersion uint64
	var remoteChannel uint64
	var mappingSynced sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT status,verification_evidence,model,channel_id,desired_version,upstream_model,
 COALESCE(newapi_channel_id,0),synced_version,COALESCE(confirmed_mirror_operation_id,'') FROM channel_mappings WHERE id=? FOR SHARE`, fixed.MappingID).
		Scan(&mappingStatus, &evidence, &model, &channelID, &mappingVersion, &upstream, &remoteChannel, &mappingSynced, &confirmedOperation)
	if errors.Is(err, sql.ErrNoRows) {
		return release()
	}
	if err != nil {
		return false, err
	}
	mapping := billing.ChannelMapping{
		Status: billing.MappingStatus(mappingStatus), VerificationEvidence: evidence,
	}
	if mapping.Status != billing.MappingActive || model != fixed.Model || channelID != fixed.Contract.ChannelID ||
		upstream != fixed.UpstreamModel ||
		mappingVersion != fixed.MappingVersion || remoteChannel != fixed.ChannelID ||
		!mappingSynced.Valid || uint64(mappingSynced.Int64) != mappingVersion ||
		!mapping.ImageProtocolRunnable() {
		return release()
	}
	// Versions alone do not prove that the currently referenced ACK is applied.
	// Model, channel and mapping are already locked; verify that exact operation.
	if confirmedOperation == "" {
		return release()
	}
	var appliedOperation string
	err = tx.QueryRowContext(ctx, `SELECT id FROM channel_mirror_operations
 WHERE id=? AND mapping_id=? AND channel_id=? AND mapping_version=? AND channel_version=?
 AND remote_channel_id=? AND status='applied' FOR SHARE`, confirmedOperation, fixed.MappingID, channelID, mappingVersion, channelDesired, remoteChannel).Scan(&appliedOperation)
	if errors.Is(err, sql.ErrNoRows) {
		return release()
	}
	if err != nil {
		return false, err
	}
	execution, err := mapping.ImageExecution(fixedSize(fixed.Execution))
	if err != nil || (execution == nil) != (fixed.Execution == nil) ||
		(execution != nil && !reflect.DeepEqual(*execution, *fixed.Execution)) {
		return release()
	}
	result, err := tx.ExecContext(ctx, "UPDATE image_api_reservations SET state='hold',updated_at=? WHERE request_id=? AND state='reserved' AND freeze_id IS NOT NULL", now, id)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return count == 1, nil
}

// releaseReservedTx is shared by claim-time rejection and stale reservation cleanup.
// The caller holds the reservation lock and commits the wallet and state together.
func (s *Service) releaseReservedTx(ctx context.Context, tx *sql.Tx, r Record, now time.Time) error {
	if r.State != "reserved" || r.Fixed == nil || r.FreezeID == "" || r.ForkRequestID != "" ||
		r.ProviderRequestID != "" || len(r.Result) != 0 || r.SaleAmount <= 0 || r.Sources.Total() != r.SaleAmount {
		return ErrConflict
	}
	cmd := wallet.WriteCommand{UserID: r.UserID, TransactionNo: "image-resolve:" + r.RequestID, Type: wallet.TransactionUnfreeze, Amount: r.SaleAmount, RelatedTransactionID: &r.FreezeID, Sources: r.Sources}
	m, err := mutation(cmd, now)
	if err != nil {
		return err
	}
	if _, err = s.wallet.ApplyMutationTx(ctx, tx, m); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, "UPDATE image_api_reservations SET state='released',updated_at=? WHERE request_id=? AND state='reserved' AND freeze_id IS NOT NULL", now, r.RequestID)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrConflict
	}
	return nil
}

// Only commercial reservations that never crossed the durable HOLD boundary
// can be cancelled by age. HOLD is not a lease and is never retried or refunded
// by this sweep. Use the existing reconciliation worker, not a new scheduler.
const staleReservedFilter = `state='reserved' AND fixed_image IS NOT NULL AND freeze_id IS NOT NULL
 AND COALESCE(fork_request_id,'')='' AND COALESCE(provider_request_id,'')='' AND result_json IS NULL AND updated_at<?`

func (s *Service) ReleaseStaleReserved(ctx context.Context, before time.Time, limit int) (int, error) {
	if before.IsZero() || before.After(time.Now().UTC()) || limit < 1 || limit > 1000 {
		return 0, ErrValidation
	}
	type candidate struct{ id, user, key string }
	rows, err := s.db.QueryContext(ctx, "SELECT request_id,user_id,api_key_id FROM image_api_reservations WHERE "+staleReservedFilter+" ORDER BY updated_at,request_id LIMIT ?", before.UTC(), limit)
	if err != nil {
		return 0, err
	}
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err = rows.Scan(&c.id, &c.user, &c.key); err != nil {
			rows.Close()
			return 0, err
		}
		candidates = append(candidates, c)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, err
	}
	released := 0
	var failures error
	for _, c := range candidates {
		if err := ctx.Err(); err != nil {
			return released, errors.Join(failures, err)
		}
		ok, err := s.releaseStaleReserved(ctx, c.id, c.user, c.key, before)
		if err != nil {
			failures = errors.Join(failures, err)
		} else if ok {
			released++
		}
	}
	return released, failures
}

func (s *Service) releaseStaleReserved(ctx context.Context, id, user, key string, before time.Time) (bool, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	// Same owner -> reservation order as Claim. Revocation cannot strand funds.
	var owner, token string
	err = tx.QueryRowContext(ctx, lockActiveReservationOwner, key, user).Scan(&owner, &token)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	r, err := scan(tx.QueryRowContext(ctx, "SELECT "+columns+" FROM image_api_reservations WHERE request_id=? AND "+staleReservedFilter+" FOR UPDATE", id, before.UTC()))
	if errors.Is(err, sql.ErrNoRows) {
		return false, tx.Commit()
	}
	if err != nil {
		return false, err
	}
	if r.UserID != user || r.KeyID != key {
		return false, ErrConflict
	}
	if err = s.releaseReservedTx(ctx, tx, r, time.Now().UTC()); err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func fixedSize(execution *billing.ImageExecution) string {
	if execution == nil {
		return ""
	}
	return execution.Size
}

// Resolve accepts authenticated fixture-provider facts only. The provider must
// echo the submitted request ID, so an uncorrelated bill cannot move funds.
func (s *Service) Resolve(ctx context.Context, id, providerID string, billable bool) (Record, error) {
	return s.ResolveResult(ctx, id, providerID, billable, nil)
}

func (s *Service) ResolveResult(ctx context.Context, id, providerID string, billable bool, result json.RawMessage) (Record, error) {
	return s.resolveResult(ctx, id, providerID, billable, result, "")
}

func (s *Service) ResolveLog(ctx context.Context, id, providerID string, billable bool, logID string) (Record, error) {
	if !validHex(logID, 32) {
		return Record{}, ErrValidation
	}
	return s.resolveResult(ctx, id, providerID, billable, nil, logID)
}

func (s *Service) resolveResult(ctx context.Context, id, providerID string, billable bool, result json.RawMessage, logID string) (Record, error) {
	if !validHex(id, 32) || providerID != id || (len(result) > 0 && !json.Valid(result)) {
		return Record{}, ErrValidation
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return Record{}, err
	}
	defer tx.Rollback()
	r, err := scan(tx.QueryRowContext(ctx, "SELECT "+columns+" FROM image_api_reservations WHERE request_id=? FOR UPDATE", id))
	if err != nil {
		return r, err
	}
	target := "released"
	typ := wallet.TransactionUnfreeze
	if billable {
		target = "charged"
		typ = wallet.TransactionConsume
	}
	if r.State == target {
		if len(result) > 0 {
			var before, after any
			if json.Unmarshal(r.Result, &before) != nil || json.Unmarshal(result, &after) != nil || !reflect.DeepEqual(before, after) {
				return Record{}, ErrConflict
			}
		}
		r.Idempotent = true
		return r, tx.Commit()
	}
	if r.State != "hold" || r.SaleAmount <= 0 || r.Sources.Total() != r.SaleAmount {
		return Record{}, ErrConflict
	}
	if len(r.Result) > 0 {
		if len(result) == 0 {
			result = r.Result
		} else {
			var before, after any
			if json.Unmarshal(r.Result, &before) != nil || json.Unmarshal(result, &after) != nil || !reflect.DeepEqual(before, after) {
				return Record{}, ErrConflict
			}
		}
	}
	now := time.Now().UTC()
	cmd := wallet.WriteCommand{UserID: r.UserID, TransactionNo: "image-resolve:" + id, Type: typ, Amount: r.SaleAmount, RelatedTransactionID: &r.FreezeID, Sources: r.Sources}
	if logID != "" {
		cmd.RelatedLogID = &logID
	}
	if billable {
		cmd.ConsumeFrom = wallet.ScopeFrozen
		location, e := time.LoadLocation("Asia/Shanghai")
		if e != nil {
			return Record{}, e
		}
		created := r.CreatedAt.In(location)
		day := time.Date(created.Year(), created.Month(), created.Day(), 0, 0, 0, 0, location)
		cmd.RebateBusinessDate = &day
	}
	m, err := mutation(cmd, now)
	if err != nil {
		return Record{}, err
	}
	if _, err = s.wallet.ApplyMutationTx(ctx, tx, m); err != nil {
		return Record{}, err
	}
	var storedResult any
	if len(result) > 0 {
		storedResult = []byte(result)
	}
	_, err = tx.ExecContext(ctx, "UPDATE image_api_reservations SET state=?,provider_request_id=?,result_json=?,updated_at=? WHERE request_id=?", target, providerID, storedResult, now, id)
	if err != nil {
		return Record{}, err
	}
	r.State = target
	r.ProviderRequestID = providerID
	r.Result = append(json.RawMessage(nil), result...)
	return r, tx.Commit()
}

func mutation(cmd wallet.WriteCommand, now time.Time) (wallet.Mutation, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return wallet.Mutation{}, err
	}
	return wallet.Mutation{WriteCommand: cmd, TransactionID: hex.EncodeToString(raw[:16]), OutboxEventID: hex.EncodeToString(raw[16:]), CreatedAt: now}, nil
}
