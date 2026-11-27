package ingest

import "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"

func BuildFixedImageRequestLog(id string, row ParsedRow, a Attribution, f billing.FixedImageSnapshot) (billing.RequestLog, error) {
	d := f.Decide(row.Raw.ImageFacts, row.Raw.Status, row.Raw.RequestPath)
	if d.State == billing.ImageHold {
		return billing.RequestLog{}, ErrImageContractUnknown
	}
	cost, upstream, margin, err := f.Amounts(d.Quantity)
	if err != nil {
		return billing.RequestLog{}, err
	}
	log := billing.RequestLog{ID: id, NewAPILogID: row.Raw.ID, UserID: a.UserID, APIKeyID: a.APIKeyID, NewAPITokenID: row.Raw.TokenID, Model: f.Model, UpstreamModel: row.Raw.UpstreamModel, ChannelID: row.Raw.ChannelID, RequestType: billing.RequestImage, PromptTokens: row.Raw.PromptTokens, CachedPromptTokens: row.Raw.CachedPromptTokens, CompletionTokens: row.Raw.CompletionTokens, ImageCount: &d.Quantity, UnitPriceSnapshot: &f.UnitPrice, Cost: cost, UpstreamCost: &upstream, GrossMargin: &margin, NewAPIQuota: row.Quota, LatencyMS: row.Raw.LatencyMS, Status: row.Raw.Status, ErrorCode: row.Raw.ErrorCode, CreatedAt: row.Raw.CreatedAt, ImageBillingSnapshot: &billing.ImageBillingSnapshot{Version: 2, Mode: "fixed_contract", Fixed: &f, RequestID: row.Raw.RequestID, Facts: row.Raw.ImageFacts, RequestPath: row.Raw.RequestPath, IsStream: row.Raw.IsStream, LegacyImageCount: row.Raw.ImageCount, Decision: d}}
	if err := log.Validate(); err != nil {
		return billing.RequestLog{}, ErrImageContractUnknown
	}
	return log, nil
}

func BuildImageRequestLog(id string, row ParsedRow, a Attribution, b billing.ImageRequestBinding) (billing.RequestLog, error) {
	if !IsImageRow(row.Raw) || row.RequestType != billing.RequestImage || row.Raw.RequestID != b.RequestID || row.Raw.PublicModel != b.PublicModel || row.Raw.ChannelID == nil || *row.Raw.ChannelID != b.ChannelID || row.Raw.TokenID != b.NewAPITokenID || row.Raw.UpstreamModel != b.UpstreamModel || a.UserID != b.UserID || a.APIKeyID != b.APIKeyID || b.Validate() != nil {
		return billing.RequestLog{}, ErrImageContractUnknown
	}
	d := billing.DecideImageCharge(row.Raw.ImageFacts, row.Raw.Status, row.Raw.IsStream, row.Raw.RequestPath, b.Contract)
	if d.State == billing.ImageHold {
		return billing.RequestLog{}, ErrImageContractUnknown
	}
	cost, upstream, margin, err := billing.ImageAmounts(d.Quantity, b.Contract)
	if err != nil {
		return billing.RequestLog{}, err
	}
	log := billing.RequestLog{ID: id, NewAPILogID: row.Raw.ID, UserID: a.UserID, APIKeyID: a.APIKeyID, NewAPITokenID: row.Raw.TokenID, Model: b.PublicModel, UpstreamModel: row.Raw.UpstreamModel, ChannelID: row.Raw.ChannelID, ChannelName: row.Raw.ChannelName, RequestType: billing.RequestImage, PromptTokens: row.Raw.PromptTokens, CachedPromptTokens: row.Raw.CachedPromptTokens, CompletionTokens: row.Raw.CompletionTokens, ImageCount: &d.Quantity, UnitPriceSnapshot: b.Contract.SellingPrice, Cost: cost, UpstreamCost: &upstream, GrossMargin: &margin, NewAPIQuota: row.Quota, LatencyMS: row.Raw.LatencyMS, Status: row.Raw.Status, ErrorCode: row.Raw.ErrorCode, CreatedAt: row.Raw.CreatedAt,
		ImageBillingSnapshot: &billing.ImageBillingSnapshot{Version: 1, Binding: b, Facts: row.Raw.ImageFacts, RequestPath: row.Raw.RequestPath, IsStream: row.Raw.IsStream, LegacyImageCount: row.Raw.ImageCount, Decision: d}}
	if id == "" {
		return billing.RequestLog{}, billing.ErrValidation
	}
	if err := log.Validate(); err != nil {
		return billing.RequestLog{}, err
	}
	return log, nil
}
