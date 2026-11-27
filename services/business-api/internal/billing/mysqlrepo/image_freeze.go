package mysqlrepo

import (
	"context"
	"database/sql"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"reflect"
)

// 调用方持有模型锁；发布、改价和 Mapping 修改因此不能交错越过冻结。
func imageFrozenTx(ctx context.Context, tx *sql.Tx, p billing.ModelPricing) (bool, error) {
	if p.Type != billing.TypeImage {
		return false, nil
	}
	if p.V1Status == billing.V1Enabled {
		return true, nil
	}
	var frozen bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM model_pricing_revisions WHERE model=? AND JSON_UNQUOTE(JSON_EXTRACT(snapshot,'$.v1_status'))='enabled') OR EXISTS(SELECT 1 FROM audit_logs WHERE resource_id=? AND action='model_catalog.enable' AND outcome='succeeded') OR EXISTS(SELECT 1 FROM request_logs WHERE model=? AND request_type='image')`, p.Model, p.Model, p.Model).Scan(&frozen)
	return frozen, err
}
func guardImagePriceTx(ctx context.Context, tx *sql.Tx, before, after billing.ModelPricing) error {
	frozen, err := imageFrozenTx(ctx, tx, before)
	if err != nil {
		return err
	}
	after.ID = before.ID
	if frozen && !billing.ImagePriceIdentityEqual(before, after) {
		return billing.ErrImagePricingFrozen
	}
	return nil
}
func guardImageMappingPatchTx(ctx context.Context, tx *sql.Tx, before, after billing.ChannelMapping, currentRevision uint64) error {
	if before.HasImageAdapterAttestation() != after.HasImageAdapterAttestation() ||
		!reflect.DeepEqual(before.ImageAdapterAttestation(), after.ImageAdapterAttestation()) {
		return billing.ErrImagePricingFrozen
	}
	previous, previousErr := billing.ParseFixedImageContract(before.VerificationEvidence)
	next, nextErr := billing.ParseFixedImageContract(after.VerificationEvidence)
	// A PATCH cannot introduce a confirmed explicit profile on a historical row.
	if !before.DeclaresImageCapabilities() && after.DeclaresImageCapabilities() && !after.HasPlannedImageContract() {
		return billing.ErrImagePricingFrozen
	}
	if nextErr == nil && before.HasPlannedImageContract() {
		return billing.ErrImagePricingFrozen
	}
	if !before.DeclaresImageCapabilities() && !after.DeclaresImageCapabilities() {
		if err := guardImageMappingTx(ctx, tx, before, after); err != nil {
			return err
		}
		if nextErr == nil && (previousErr != nil || !reflect.DeepEqual(previous, next)) && next.ValidateWriteSources() != nil {
			return billing.ErrValidation
		}
		return nil
	}
	if !after.DeclaresImageCapabilities() || before.Model != after.Model || before.ChannelID != after.ChannelID ||
		before.UpstreamModel != after.UpstreamModel || before.CostRatio != after.CostRatio {
		return billing.ErrImagePricingFrozen
	}
	// PATCH may maintain a configuration, but cannot create or replace an attestation.
	if (previousErr != nil && nextErr == nil) ||
		(previousErr == nil && (nextErr != nil || !reflect.DeepEqual(previous, next))) ||
		(before.Status != billing.MappingActive && after.Status == billing.MappingActive) {
		return billing.ErrImagePricingFrozen
	}
	nextRevision, _ := after.ImageEvidencePricingRevision()
	if before.DeclaresImageCapabilities() {
		oldRevision, err := before.ImageEvidencePricingRevision()
		if err != nil || oldRevision != nextRevision || (previousErr == nil && !before.SameImageDeclaration(after)) {
			return billing.ErrImagePricingFrozen
		}
	} else if nextRevision != 0 && nextRevision != currentRevision {
		return billing.ErrValidation
	}
	historical := previousErr == nil
	if before.DeclaresImageCapabilities() && previousErr != nil {
		oldPlan, oldErr := before.PlannedImageContract()
		newPlan, newErr := after.PlannedImageContract()
		if oldErr != nil || newErr != nil || oldPlan.Supplier != newPlan.Supplier || oldPlan.BaseURL != newPlan.BaseURL ||
			oldPlan.CredentialFingerprint != newPlan.CredentialFingerprint {
			return billing.ErrImagePricingFrozen
		}
		historical = true
	}
	pricing, err := scanPricing(tx.QueryRowContext(ctx, "SELECT "+pricingColumns+" FROM model_pricing WHERE model=?", before.Model))
	if err != nil {
		return err
	}
	return validateImageMappingWriteTx(ctx, tx, pricing, after, historical)
}

func guardImageMappingTx(ctx context.Context, tx *sql.Tx, before, after billing.ChannelMapping) error {
	if before.HasImageAdapterAttestation() != after.HasImageAdapterAttestation() ||
		!reflect.DeepEqual(before.ImageAdapterAttestation(), after.ImageAdapterAttestation()) {
		return billing.ErrImagePricingFrozen
	}
	if before.Model != after.Model {
		target, err := scanPricing(tx.QueryRowContext(ctx, "SELECT "+pricingColumns+" FROM model_pricing WHERE model=?", after.Model))
		if err != nil {
			return err
		}
		if target.Type == billing.TypeImage {
			return billing.ErrImagePricingFrozen
		}
	}
	p, err := scanPricing(tx.QueryRowContext(ctx, "SELECT "+pricingColumns+" FROM model_pricing WHERE model=?", before.Model))
	if err != nil {
		return err
	}
	if after.DeclaresImageCapabilities() && (p.Type != billing.TypeImage || before.Model != after.Model) {
		return billing.ErrValidation
	}
	frozen, err := imageFrozenTx(ctx, tx, p)
	if err != nil {
		return err
	}
	if frozen && (before.Model != after.Model || before.ChannelID != after.ChannelID || before.UpstreamModel != after.UpstreamModel || before.CostRatio != after.CostRatio) {
		return billing.ErrImagePricingFrozen
	}
	if frozen {
		a, ae := billing.ParseFixedImageContract(before.VerificationEvidence)
		b, be := billing.ParseFixedImageContract(after.VerificationEvidence)
		if ae == nil && (be != nil || !reflect.DeepEqual(a, b)) {
			return billing.ErrImagePricingFrozen
		}
	}
	return nil
}

// 已放行图片的账户身份不能原地替换；异步 Mirror 不能消除旧路由窗口。
func verifyChannelModelsTx(ctx context.Context, tx *sql.Tx, channelID string, locked []string) error {
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT model FROM channel_mappings WHERE channel_id=? ORDER BY model`, channelID)
	if err != nil {
		return err
	}
	var current []string
	for rows.Next() {
		var model string
		if err = rows.Scan(&model); err != nil {
			rows.Close()
			return err
		}
		current = append(current, model)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(current, locked) {
		return billing.ErrVersionConflict
	}
	return nil
}

func guardImageChannelIdentityTx(ctx context.Context, tx *sql.Tx, channelID string, lockedModels []string) error {
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT p.model FROM model_pricing p JOIN channel_mappings m ON m.model=p.model WHERE m.channel_id=? AND p.type='image' AND NOT `+imageConfigurationOnlySQL+` ORDER BY p.model`, channelID)
	if err != nil {
		return err
	}
	var models []string
	for rows.Next() {
		var model string
		if err = rows.Scan(&model); err != nil {
			rows.Close()
			return err
		}
		models = append(models, model)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, model := range models {
		locked := false
		for _, known := range lockedModels {
			if model == known {
				locked = true
				break
			}
		}
		if !locked {
			return billing.ErrVersionConflict
		}
		p, err := scanPricing(tx.QueryRowContext(ctx, "SELECT "+pricingColumns+" FROM model_pricing WHERE model=?", model))
		if err != nil {
			return err
		}
		frozen, err := imageFrozenTx(ctx, tx, p)
		if err != nil {
			return err
		}
		if frozen {
			return billing.ErrImagePricingFrozen
		}
	}
	return nil
}
