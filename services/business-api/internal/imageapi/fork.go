package imageapi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

type credentialContextKey struct{}
type imageBindingContextKey struct{}

var hmacVersion = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,15}$`)

// NewIsolatedHandler uses the normal gate credential and a loopback fixed Fork.
// Mock prices and this entry point are available only inside Linux isolation.
func NewIsolatedHandler(db *sql.DB, forkURL, secret, version string) (Handler, error) {
	u, err := url.Parse(forkURL)
	if !billing.AllowMockImageContract() || db == nil || len(secret) < 32 || version == "" || err != nil || u.Scheme != "http" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || net.ParseIP(u.Hostname()) == nil || !net.ParseIP(u.Hostname()).IsLoopback() {
		return Handler{}, ErrValidation
	}
	return newForkHandler(db, forkURL, secret, version, "", "", false), nil
}

// NewCommercialHandler uses the fixed internal Fork and enables only confirmed real contracts.
func NewCommercialHandler(db *sql.DB, secret, version, previousSecret, previousVersion string) (Handler, error) {
	if db == nil || len(secret) < 32 || !hmacVersion.MatchString(version) ||
		(previousSecret == "") != (previousVersion == "") ||
		previousVersion != "" && (len(previousSecret) < 32 || !hmacVersion.MatchString(previousVersion) || previousVersion == version) {
		return Handler{}, ErrValidation
	}
	return newForkHandler(db, "http://newapi:3000", secret, version, previousSecret, previousVersion, true), nil
}

func newForkHandler(db *sql.DB, forkURL, secret, version, previousSecret, previousVersion string, commercial bool) Handler {
	s := New(db)
	s.commercial = commercial
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	h := Handler{Service: s, Provider: &forkProvider{service: s, baseURL: forkURL, client: &http.Client{Transport: transport, Timeout: 90 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}}
	h.Authenticate = func(r *http.Request) (string, string, error) {
		auth := r.Header.Values("Authorization")
		if len(auth) != 1 || !strings.HasPrefix(auth[0], "Bearer sk-una-") || len(auth[0]) > 263 {
			return "", "", ErrValidation
		}
		raw := strings.TrimPrefix(auth[0], "Bearer ")
		if len(raw) < 16 || strings.ContainsAny(raw, " \t\r\n,") {
			return "", "", ErrValidation
		}
		mac := hmac.New(sha256.New, []byte(secret))
		_, _ = mac.Write([]byte(raw))
		var previousHash string
		if previousVersion != "" {
			previousMAC := hmac.New(sha256.New, []byte(previousSecret))
			_, _ = previousMAC.Write([]byte(raw))
			previousHash = hex.EncodeToString(previousMAC.Sum(nil))
		}
		var user, key string
		var matches int
		err := db.QueryRowContext(r.Context(), `SELECT k.user_id,k.id,COUNT(*) OVER() FROM api_keys k JOIN users u ON u.id=k.user_id
 WHERE ((k.key_hash_lookup=? AND BINARY k.hmac_version=?) OR (?<>'' AND k.key_hash_lookup=? AND BINARY k.hmac_version=?))
 AND k.status='active' AND k.revoked_at IS NULL AND u.status='active' AND u.provisioning_status='ready' LIMIT 1`,
			hex.EncodeToString(mac.Sum(nil)), version, previousVersion, previousHash, previousVersion).Scan(&user, &key, &matches)
		if err != nil {
			return "", "", err
		}
		if matches != 1 {
			return "", "", ErrValidation
		}
		*r = *r.WithContext(context.WithValue(r.Context(), credentialContextKey{}, raw))
		return user, key, nil
	}
	h.Pricing = func(ctx context.Context, model string) (billing.AdminPricingView, error) {
		var raw []byte
		err := db.QueryRowContext(ctx, `SELECT r.snapshot FROM model_pricing p JOIN model_pricing_revisions r ON r.model=p.model AND r.revision=p.revision WHERE p.model=BINARY ? AND p.type='image' AND p.pricing_unit='per_image' AND p.status='active' AND p.v1_status='enabled' AND p.serving=TRUE`, model).Scan(&raw)
		if err != nil {
			return billing.AdminPricingView{}, err
		}
		p, err := billing.PricingFromRevision(raw)
		if err != nil {
			return billing.AdminPricingView{}, err
		}
		if p.Pricing.Model != model {
			return billing.AdminPricingView{}, ErrValidation
		}
		return billing.ProjectAdminPricing(p), nil
	}
	return h
}

func commercialContract(ctx context.Context, tx *sql.Tx, pricing billing.VersionedModelPricing, now time.Time, input imageInput) (billing.FixedImageSnapshot, error) {
	var snapshot billing.MirrorExecutionSnapshot
	var raw []byte
	var evidence []byte
	var remote uint64
	var channel, supplier, baseURL, fingerprint, upstream string
	err := tx.QueryRowContext(ctx, `
  SELECT o.execution_snapshot,o.remote_channel_id,c.id,c.provider,c.base_url,cc.secret_fingerprint,m.upstream_model,m.verification_evidence
  FROM model_pricing p
  JOIN channel_mappings m ON m.model=p.model
  JOIN upstream_channels c ON c.id=m.channel_id
  JOIN channel_credentials cc ON cc.channel_id=c.id
  JOIN channel_mirror_operations o ON o.id=m.confirmed_mirror_operation_id
   AND o.mapping_id=m.id AND o.mapping_version=m.desired_version AND o.channel_version=c.desired_version
   AND o.remote_channel_id=m.newapi_channel_id AND m.synced_version=m.desired_version AND c.synced_version=c.desired_version
  WHERE p.id=? AND p.revision=? AND p.status='active' AND p.v1_status='enabled' AND p.serving=TRUE
   AND m.status='active' AND c.status='active' AND c.adapter_type='openai-compatible' AND o.status='applied'
   AND NOT EXISTS (SELECT 1 FROM channel_mappings other WHERE other.model=p.model AND other.status='active' AND other.id<>m.id)
  FOR SHARE`, pricing.Pricing.ID, pricing.Revision).Scan(&raw, &remote, &channel, &supplier, &baseURL, &fingerprint, &upstream, &evidence)
	if err != nil {
		return billing.FixedImageSnapshot{}, err
	}
	mapping := billing.ChannelMapping{VerificationEvidence: evidence}
	if !mapping.ImageProtocolRunnable() ||
		json.Unmarshal(raw, &snapshot) != nil || snapshot.Version != 1 || !snapshot.Accepting || snapshot.GateGeneration == 0 || snapshot.GateOperationID == "" ||
		snapshot.MappingEnabled == nil || !*snapshot.MappingEnabled || !reflect.DeepEqual(snapshot.Pricing, billing.ProjectAdminPricing(pricing)) || snapshot.FixedImage == nil {
		return billing.FixedImageSnapshot{}, ErrValidation
	}
	fixed := *snapshot.FixedImage
	c := fixed.Contract
	if c.Scope != "real" || c.ValidateAcceptedAt(now) != nil || fixed.PricingID != pricing.Pricing.ID ||
		fixed.Revision != pricing.Revision || fixed.Model != pricing.Pricing.Model || fixed.UnitPrice != *pricing.Pricing.UnitPrice ||
		fixed.ProcurementPrice != *pricing.Pricing.CostUnitPrice || fixed.ChannelID != remote ||
		fixed.MappingID != snapshot.MappingID || fixed.MappingVersion != snapshot.MappingVersion || fixed.CostRatio.String() != snapshot.CostRatio ||
		fixed.PublishedAt.IsZero() || fixed.PublishedAt.After(now) ||
		c.ChannelID != channel || c.Supplier != supplier || fixed.Supplier != supplier || supplier != pricing.Pricing.Provider || c.BaseURL != baseURL ||
		c.CredentialFingerprint != fingerprint || c.UpstreamModel != upstream || fixed.UpstreamModel != upstream {
		return billing.FixedImageSnapshot{}, ErrValidation
	}
	execution, err := mapping.ImageExecution(input.Size)
	if err != nil || (execution == nil) != (fixed.Execution == nil) {
		return billing.FixedImageSnapshot{}, ErrValidation
	}
	legacyOptions := input.ResponseFormat != "" || input.Watermark != nil || input.PromptExtend != nil
	if legacyOptions && (strings.HasPrefix(strings.ToLower(upstream), "gpt-image-") || strings.HasPrefix(strings.ToLower(upstream), "chatgpt-image-")) {
		return billing.FixedImageSnapshot{}, ErrValidation
	}
	if execution != nil && (execution.Profile != fixed.Execution.Profile || execution.CapabilitiesDigest != fixed.Execution.CapabilitiesDigest ||
		legacyOptions || input.Model != fixed.Model || input.Prompt == "") {
		return billing.FixedImageSnapshot{}, ErrValidation
	}
	fixed.Execution = execution
	return fixed, nil
}

type forkProvider struct {
	service *Service
	baseURL string
	client  *http.Client
}

func (p *forkProvider) Generate(ctx context.Context, id string, body json.RawMessage) (ProviderResult, error) {
	key, ok := ctx.Value(credentialContextKey{}).(string)
	if !ok {
		return ProviderResult{}, ErrValidation
	}
	// Freeze owns retry semantics. One RoundTrip avoids transparent POST retries.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/v1/images/generations", bytes.NewReader(body))
	if err != nil {
		return ProviderResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	if fixed, _ := ctx.Value(imageBindingContextKey{}).(*billing.FixedImageSnapshot); fixed != nil {
		req.Header.Set("X-Una-Image-Binding", fmt.Sprintf("%s:%d:%s:%d:%d", fixed.PricingID, fixed.Revision, fixed.MappingID, fixed.MappingVersion, fixed.ChannelID))
		if fixed.Execution != nil {
			req.Header.Set("X-Una-Image-Profile", fixed.Execution.Profile)
		}
	}
	req.GetBody = nil
	resp, err := p.client.Do(req)
	if err != nil {
		return ProviderResult{}, err
	}
	defer resp.Body.Close()
	forkID := resp.Header.Get("X-Oneapi-Request-Id")
	bindCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer stop()
	if err = p.service.BindFork(bindCtx, id, forkID); err != nil {
		return ProviderResult{}, err
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20+1))
	if err != nil || len(raw) > 16<<20 {
		return ProviderResult{}, fmt.Errorf("fork image response incomplete")
	}
	if resp.StatusCode != http.StatusOK {
		return ProviderResult{}, fmt.Errorf("fork image outcome requires reconciliation")
	}
	// Project only the OpenAI image response fields needed by the caller.
	var image struct {
		Created int64 `json:"created"`
		Data    []struct {
			URL     string `json:"url,omitempty"`
			B64     string `json:"b64_json,omitempty"`
			Revised string `json:"revised_prompt,omitempty"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &image) != nil || len(image.Data) != 1 || ((image.Data[0].URL == "") == (image.Data[0].B64 == "")) {
		return ProviderResult{}, ErrValidation
	}
	payload, err := json.Marshal(image)
	return ProviderResult{RequestID: id, Decision: "pending", Image: payload}, err
}
