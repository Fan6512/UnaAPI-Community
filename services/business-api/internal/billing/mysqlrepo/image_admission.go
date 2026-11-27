package mysqlrepo

import (
	"context"
	"database/sql"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"time"
)

// Keep configuration-only rows outside existing runtime fanout and convergence checks.
const imageConfigurationOnlySQL = `(m.status='disabled' AND m.newapi_channel_id IS NULL AND COALESCE(JSON_CONTAINS_PATH(m.verification_evidence,'one','$.image_capabilities'),0)=1)`

func validateImageMappingTx(ctx context.Context, tx *sql.Tx, p billing.ModelPricing, m billing.ChannelMapping) error {
	if p.Type != billing.TypeImage {
		return nil
	}
	if m.Status == billing.MappingActive && !m.ImageProtocolRunnable() {
		return billing.ErrPublicationUnavailable
	}
	c, err := billing.ParseFixedImageContract(m.VerificationEvidence)
	if err != nil {
		return err
	}
	return validateConfirmedImageMappingTx(ctx, tx, p, m, c, !m.HasImageAdapterAttestation())
}

func validateConfirmedImageMappingTx(ctx context.Context, tx *sql.Tx, p billing.ModelPricing, m billing.ChannelMapping, c billing.FixedImageContract, allowHistoricalFingerprint bool) error {
	if c.Scope == "isolated_mock" && !billing.AllowMockImageContract() {
		return billing.ErrValidation
	}
	var now time.Time
	if err := tx.QueryRowContext(ctx, `SELECT UTC_TIMESTAMP(6)`).Scan(&now); err != nil {
		return err
	}
	if c.EffectiveUntil != nil || c.EffectiveFrom.After(now) {
		return billing.ErrValidation
	}
	return validateImageMappingIdentityTx(ctx, tx, p, m, c, allowHistoricalFingerprint)
}

func validateImageMappingWriteTx(ctx context.Context, tx *sql.Tx, p billing.ModelPricing, m billing.ChannelMapping, allowHistoricalFingerprint bool) error {
	declared := m.DeclaresImageCapabilities()
	if p.Type != billing.TypeImage {
		if declared {
			return billing.ErrValidation
		}
		return nil
	}
	if declared {
		if m.Validate() != nil || (m.Status == billing.MappingActive && !m.ImageProtocolRunnable()) {
			return billing.ErrValidation
		}
		if c, err := m.PlannedImageContract(); err == nil {
			return validateImageMappingIdentityTx(ctx, tx, p, m, c, allowHistoricalFingerprint)
		}
	}
	c, err := billing.ParseFixedImageContract(m.VerificationEvidence)
	if err != nil || c.ValidateWriteSources() != nil {
		return billing.ErrValidation
	}
	return validateConfirmedImageMappingTx(ctx, tx, p, m, c, allowHistoricalFingerprint)
}

func validateImageMappingIdentityTx(ctx context.Context, tx *sql.Tx, p billing.ModelPricing, m billing.ChannelMapping, c billing.FixedImageContract, allowHistoricalFingerprint bool) error {
	var supplier, fingerprint, baseURL string
	if err := tx.QueryRowContext(ctx, `SELECT c.provider,cc.secret_fingerprint,c.base_url FROM upstream_channels c JOIN channel_credentials cc ON cc.channel_id=c.id WHERE c.id=?`, m.ChannelID).Scan(&supplier, &fingerprint, &baseURL); err != nil {
		return err
	}
	if c.CredentialFingerprint != fingerprint {
		if !allowHistoricalFingerprint {
			return billing.ErrValidation
		}
		var known bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM audit_logs WHERE resource_id=? AND action='upstream_channel.credential' AND outcome='succeeded' AND JSON_UNQUOTE(JSON_EXTRACT(before_json,'$.credential.secret_fingerprint'))=?)`, m.ChannelID, c.CredentialFingerprint).Scan(&known); err != nil {
			return err
		}
		if !known {
			return billing.ErrValidation
		}
	}
	if c.ChannelID != m.ChannelID || c.Supplier != supplier || c.BaseURL != baseURL || p.Provider != supplier || c.UpstreamModel != m.UpstreamModel || p.Unit != billing.PerImage || p.UnitPrice == nil || p.CostUnitPrice == nil {
		return billing.ErrValidation
	}
	return nil
}
