package ingest

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

var stableTokenIDPattern = regexp.MustCompile(`^[1-9][0-9]{0,63}$`)
var safeErrorCodePattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)

// SourceCursor 只验证并规范化分页所依赖的稳定源字段。
// 时间统一截断到秒，避免 NewAPI 秒级时间戳写入 MySQL TIMESTAMP 后重复拉取误报漂移。
func SourceCursor(row RawRow) (Cursor, error) {
	id := strings.TrimSpace(row.ID)
	if id == "" || len(id) > 64 || containsControl(id) {
		return Cursor{}, fmt.Errorf("%w: newapi_log_id 缺失或无效", ErrSourceContract)
	}
	if row.CreatedAt.IsZero() {
		return Cursor{}, fmt.Errorf("%w: created_at 缺失", ErrSourceContract)
	}
	return Cursor{CreatedAt: row.CreatedAt.UTC().Truncate(time.Second), ID: id}, nil
}

func ParseLogRow(row RawRow) (ParsedRow, error) {
	cursor, err := SourceCursor(row)
	if err != nil {
		return ParsedRow{}, err
	}
	row.ID = cursor.ID
	row.CreatedAt = cursor.CreatedAt
	identity := row.RequestPriceIdentity
	if row.IdentityRequired || identity != nil {
		// 源日志只精确到秒，接受时刻可落在该完成秒内，不能补造或重选版本。
		if identity.Validate() != nil || identity.RequestID != row.RequestID || identity.PublicModel != row.PublicModel || !identity.AcceptedAt.Before(row.CreatedAt.Add(time.Second)) {
			return ParsedRow{}, fmt.Errorf("%w: request price identity invalid", ErrPricingMissing)
		}
	}
	row.TokenID = strings.TrimSpace(row.TokenID)
	row.UpstreamModel = strings.TrimSpace(row.UpstreamModel)
	row.ChannelName = strings.TrimSpace(row.ChannelName)
	row.RequestPath = strings.TrimSpace(row.RequestPath)
	row.ErrorCode = strings.TrimSpace(row.ErrorCode)
	if err := validateImageMetadata(row); err != nil {
		return ParsedRow{}, err
	}
	if !stableTokenIDPattern.MatchString(row.TokenID) {
		return ParsedRow{}, fmt.Errorf("%w: token_id 缺失或不稳定", ErrSourceContract)
	}
	if row.UpstreamModel == "" || len(row.UpstreamModel) > 100 || containsControl(row.UpstreamModel) {
		return ParsedRow{}, fmt.Errorf("%w: upstream_model 无效", billing.ErrValidation)
	}
	if len(row.ChannelName) > 100 || containsControl(row.ChannelName) || len(row.RequestPath) > 200 || containsControl(row.RequestPath) {
		return ParsedRow{}, fmt.Errorf("%w: channel/request_path 无效", billing.ErrValidation)
	}
	if row.LatencyMS < 0 || row.LatencyMS > int64(^uint32(0)) {
		return ParsedRow{}, fmt.Errorf("%w: latency_ms 无效", billing.ErrValidation)
	}
	if !validCount(row.PromptTokens) || !validCount(row.CachedPromptTokens) || !validCount(row.CompletionTokens) || !validCount(row.ImageCount) {
		return ParsedRow{}, fmt.Errorf("%w: usage count 无效", billing.ErrValidation)
	}
	if row.PromptTokens != nil && row.CachedPromptTokens != nil && *row.CachedPromptTokens > *row.PromptTokens {
		return ParsedRow{}, fmt.Errorf("%w: cached tokens 超过 prompt tokens", billing.ErrValidation)
	}
	switch row.Status {
	case billing.RequestSuccess, billing.RequestFailed, billing.RequestTimeout:
	default:
		return ParsedRow{}, fmt.Errorf("%w: request status 无效", billing.ErrValidation)
	}
	if row.ErrorCode != "" && !safeErrorCodePattern.MatchString(row.ErrorCode) {
		row.ErrorCode = "UPSTREAM_ERROR"
	}
	var quota *billing.Quota
	if strings.TrimSpace(row.Quota) != "" {
		parsed, err := billing.ParseQuota(strings.TrimSpace(row.Quota))
		if err != nil {
			return ParsedRow{}, fmt.Errorf("%w: quota 无效", billing.ErrValidation)
		}
		quota = &parsed
	}
	return ParsedRow{Raw: row, RequestType: inferRequestType(row.RequestPath), Quota: quota}, nil
}

func inferRequestType(path string) billing.RequestType {
	switch {
	case strings.HasSuffix(path, "/chat/completions") || strings.HasSuffix(path, "/responses"):
		return billing.RequestChat
	case strings.HasSuffix(path, "/embeddings"):
		return billing.RequestEmbedding
	case billing.ImageOperation(path) != "":
		return billing.RequestImage
	case strings.Contains(path, "/audio/speech"):
		return billing.RequestAudioSpeech
	case strings.Contains(path, "/audio/transcriptions"):
		return billing.RequestAudioTranscription
	case strings.Contains(path, "/rerank"):
		return billing.RequestRerank
	case strings.Contains(path, "/moderations"):
		return billing.RequestModeration
	default:
		return billing.RequestOther
	}
}

func validCount(value *int64) bool {
	return value == nil || (*value >= 0 && *value <= int64(^uint32(0)>>1))
}

func containsControl(value string) bool {
	for _, r := range value {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}
