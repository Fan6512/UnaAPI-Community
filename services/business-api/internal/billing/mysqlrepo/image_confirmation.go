package mysqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
)

func (r *Repository) ConfirmImageCandidate(ctx context.Context, actor channeladmin.Actor, mappingID string, input channeladmin.ImageConfirmation, key, hash string, now time.Time) (channeladmin.MappingView, error) {
	const scope = "channel.mapping.confirm_image"
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return channeladmin.MappingView{}, err
	}
	defer tx.Rollback()
	receiptID, err := billing.NewID()
	if err != nil {
		return channeladmin.MappingView{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO admin_command_receipts(id,actor_user_id,command_scope,idempotency_key,request_hash,resource_type,resource_id,outcome,expires_at,created_at,updated_at) VALUES(?,?,?,?,?,'channel_mapping',?,'processing',?,?,?)`, receiptID, actor.UserID, scope, key, hash, mappingID, now.Add(24*time.Hour), now, now)
	if isDuplicateKey(err) {
		_ = tx.Rollback()
		return r.replayMappingMutation(ctx, actor.UserID, scope, key, hash)
	}
	if err != nil {
		return channeladmin.MappingView{}, err
	}

	// Follow the Serving lock order and hold the account identity until the outbox commit.
	current, err := scanVersionedPricing(tx.QueryRowContext(ctx, "SELECT "+pricingColumnsWithRevision+" FROM model_pricing WHERE model=? FOR UPDATE", input.Model))
	if errors.Is(err, billing.ErrNotFound) {
		return channeladmin.MappingView{}, channeladmin.ErrNotFound
	}
	if err != nil {
		return channeladmin.MappingView{}, err
	}
	pricing, revision := current.Pricing, current.Revision
	if pricing.Model != input.Model || revision != input.ExpectedPricingRevision {
		return channeladmin.MappingView{}, channeladmin.ErrPricingRevisionConflict
	}
	if pricing.Type != billing.TypeImage || pricing.Unit != billing.PerImage || pricing.V1Status != billing.V1Candidate ||
		pricing.Status != billing.PricingActive || pricing.Serving || pricing.SalesPolicy != nil || pricing.UnitPrice == nil || pricing.CostUnitPrice == nil {
		return channeladmin.MappingView{}, billing.ErrStateTransition
	}
	if !input.AllAllowedSizesConfirmed {
		return channeladmin.MappingView{}, channeladmin.ErrValidation
	}
	if amount, err := billing.CostToWalletAmount(*pricing.UnitPrice); err != nil || amount <= 0 {
		return channeladmin.MappingView{}, channeladmin.ErrValidation
	}
	if _, err := billing.CostToWalletAmount(*pricing.CostUnitPrice); err != nil {
		return channeladmin.MappingView{}, channeladmin.ErrValidation
	}
	if frozen, err := imageFrozenTx(ctx, tx, pricing); err != nil {
		return channeladmin.MappingView{}, err
	} else if frozen {
		return channeladmin.MappingView{}, billing.ErrImagePricingFrozen
	}
	var supplier, baseURL, fingerprint, channelName, adapter, status string
	var channelVersion, credentialVersion uint64
	err = tx.QueryRowContext(ctx, `SELECT c.name,c.provider,c.base_url,c.adapter_type,c.status,c.desired_version,cc.secret_fingerprint,cc.version
 FROM upstream_channels c JOIN channel_credentials cc ON cc.channel_id=c.id WHERE c.id=? FOR UPDATE`, input.ChannelID).
		Scan(&channelName, &supplier, &baseURL, &adapter, &status, &channelVersion, &fingerprint, &credentialVersion)
	if errors.Is(err, sql.ErrNoRows) {
		return channeladmin.MappingView{}, channeladmin.ErrCredentialMissing
	}
	if err != nil {
		return channeladmin.MappingView{}, err
	}
	if channelVersion != input.ExpectedChannelVersion || credentialVersion != input.ExpectedCredentialVersion {
		return channeladmin.MappingView{}, channeladmin.ErrVersionConflict
	}
	mapping, err := mappingByIDTx(ctx, tx, mappingID, true)
	if errors.Is(err, billing.ErrNotFound) {
		return channeladmin.MappingView{}, channeladmin.ErrNotFound
	}
	if err != nil {
		return channeladmin.MappingView{}, err
	}
	if mapping.DesiredVersion != input.ExpectedVersion {
		return channeladmin.MappingView{}, channeladmin.ErrVersionConflict
	}
	if !mapping.ImageConfigurationOnly() || mapping.Model != input.Model || mapping.ChannelID != input.ChannelID ||
		mapping.ChannelName != channelName || adapter != "openai-compatible" || status != "active" {
		return channeladmin.MappingView{}, billing.ErrStateTransition
	}
	planned, err := mapping.PlannedImageContract()
	candidateRevision, revisionErr := mapping.ImageEvidencePricingRevision()
	if err != nil || revisionErr != nil || candidateRevision != revision && !(candidateRevision == 0 && revision == 1) || planned.Supplier != supplier ||
		planned.BaseURL != baseURL || planned.CredentialFingerprint != fingerprint || planned.PriceSource != input.PriceSource ||
		!planned.EffectiveFrom.Equal(input.EffectiveFrom) {
		return channeladmin.MappingView{}, channeladmin.ErrValidation
	}
	var competing bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM channel_mappings WHERE model=? AND status='active' AND id<>?)`, mapping.Model, mapping.ID).Scan(&competing); err != nil {
		return channeladmin.MappingView{}, err
	}
	if competing {
		return channeladmin.MappingView{}, billing.ErrStateTransition
	}
	evidence, err := mapping.ConfirmImageEvidence(input.RulesSource, input.CapabilitySource, input.ContractVersion)
	if err != nil {
		return channeladmin.MappingView{}, err
	}
	before := projectMappingValue(mapping, channeladmin.OutboxSummary{})
	mapping.VerificationEvidence = evidence
	mapping.Status = billing.MappingActive
	contract, err := billing.ParseFixedImageContract(evidence)
	if err != nil {
		return channeladmin.MappingView{}, err
	}
	fixed := billing.FixedImageSnapshot{UnitPrice: *pricing.UnitPrice, ProcurementPrice: *pricing.CostUnitPrice, CostRatio: mapping.CostRatio, Contract: contract}
	_, procurement, _, err := fixed.Amounts(1)
	if err != nil || procurement.String() != input.ProcurementPrice {
		return channeladmin.MappingView{}, channeladmin.ErrValidation
	}
	if _, err := billing.CostToWalletAmount(procurement); err != nil {
		return channeladmin.MappingView{}, channeladmin.ErrValidation
	}
	pricing.V1Status = billing.V1Enabled
	command := billing.AdmissionEnableCommand{Pricing: pricing, Capabilities: billing.ModelCapabilities{Model: mapping.Model, MaxContext: 1, APIFormat: "openai"}, Mapping: mapping, OperatorID: actor.UserID, RequireConsistentRouting: true}
	if err := validateEnableCandidate(command); err != nil {
		return channeladmin.MappingView{}, err
	}
	if err := enableCandidateTx(ctx, tx, command, mappingID); err != nil {
		return channeladmin.MappingView{}, err
	}
	published, err := scanVersionedPricing(tx.QueryRowContext(ctx, "SELECT "+pricingColumnsWithRevision+" FROM model_pricing WHERE id=?", pricing.ID))
	if err != nil {
		return channeladmin.MappingView{}, err
	}
	snapshot, err := json.Marshal(billing.ProjectAdminPricing(published))
	if err != nil {
		return channeladmin.MappingView{}, err
	}
	revisionID, err := billing.NewID()
	if err != nil {
		return channeladmin.MappingView{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO model_pricing_revisions(id,model,revision,snapshot,changed_by,reason,idempotency_key,created_at) VALUES(?,?,?,?,?,?,?,?)`, revisionID, mapping.Model, published.Revision, snapshot, actor.UserID, input.Reason, key, now)
	if err != nil {
		return channeladmin.MappingView{}, err
	}
	mapping, err = mappingByIDTx(ctx, tx, mappingID, true)
	if err != nil {
		return channeladmin.MappingView{}, err
	}
	view := projectMappingValue(mapping, channeladmin.OutboxSummary{Status: "pending"})
	view.ModelState = published.Pricing.V1Status
	view.Serving = &published.Pricing.Serving
	beforeJSON, err := json.Marshal(before)
	if err != nil {
		return channeladmin.MappingView{}, err
	}
	afterJSON, err := json.Marshal(view)
	if err != nil {
		return channeladmin.MappingView{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(actor_user_id,actor_role,action,resource_type,resource_id,reason,idempotency_key,outcome,resource_version,before_json,after_json,request_id,ip,created_at)
 VALUES(?,?,'channel_mapping.confirm_image','channel_mapping',?,?,?,'succeeded',?,?,?,?,?,?)`, actor.UserID, actor.Role, mappingID, input.Reason, key, mapping.DesiredVersion, beforeJSON, afterJSON, nullAdminString(actor.RequestID), nullAdminString(actor.IP), now)
	if err != nil {
		return channeladmin.MappingView{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE admin_command_receipts SET outcome='succeeded',response_json=?,updated_at=? WHERE id=? AND outcome='processing'`, afterJSON, now, receiptID); err != nil {
		return channeladmin.MappingView{}, err
	}
	return view, tx.Commit()
}
