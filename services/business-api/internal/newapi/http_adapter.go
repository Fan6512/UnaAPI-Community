package newapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	contractVersion = "una-token-provision.v1"
	createPath      = "/api/una/internal/tokens"
	recoverPath     = "/api/una/internal/tokens/recover"
	maxResponseBody = 16 << 10
	defaultTimeout  = 5 * time.Second
	rawKeyBodySize  = 48
)

type HTTPAdapterConfig struct {
	BaseURL           string
	MachineCredential string
	OwnerUserID       int
	Timeout           time.Duration
	Client            *http.Client
}

type HTTPAdapter struct {
	baseURL           string
	machineCredential string
	ownerUserID       int
	client            *http.Client
}

type createTokenRequest struct {
	OwnerUserID int    `json:"owner_user_id"`
	Name        string `json:"name"`
	Quota       int    `json:"quota"`
	Status      int    `json:"status"`
}

type createTokenResponse struct {
	ContractVersion string `json:"contract_version"`
	ExternalID      string `json:"external_id"`
	RawKey          string `json:"raw_key"`
	DisplayPrefix   string `json:"display_prefix"`
	Last4           string `json:"last4"`
	Replayed        bool   `json:"replayed"`
}

type disableTokenResponse struct {
	ContractVersion string `json:"contract_version"`
	ExternalID      string `json:"external_id"`
	Status          string `json:"status"`
}

type recoveryExpiredResponse struct {
	ContractVersion string `json:"contract_version"`
	Error           string `json:"error"`
	ErrorCode       string `json:"error_code"`
	ExternalID      string `json:"external_id"`
}

func NewHTTPAdapter(config HTTPAdapterConfig) (*HTTPAdapter, error) {
	baseURL, err := normalizeBaseURL(config.BaseURL)
	if err != nil {
		return nil, err
	}
	credential := strings.TrimSpace(config.MachineCredential)
	if !validMachineCredential(credential) {
		return nil, ErrInvalidRequest
	}
	if config.OwnerUserID <= 0 {
		return nil, ErrInvalidRequest
	}
	if config.Timeout <= 0 {
		config.Timeout = defaultTimeout
	}
	var client http.Client
	if config.Client != nil {
		client = *config.Client
	}
	client.Timeout = config.Timeout
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &HTTPAdapter{
		baseURL:           baseURL,
		machineCredential: credential,
		ownerUserID:       config.OwnerUserID,
		client:            &client,
	}, nil
}

func (a *HTTPAdapter) CreateToken(ctx context.Context, command CreateTokenCommand) (Token, error) {
	decoded, status, err := a.requestToken(ctx, createPath, command)
	if err != nil {
		return Token{}, err
	}
	if !validCreateResponse(decoded, status) {
		return Token{}, ErrInvalidResponse
	}
	return Token{ExternalID: decoded.ExternalID, RawKey: decoded.RawKey}, nil
}

func (a *HTTPAdapter) RecoverToken(ctx context.Context, command CreateTokenCommand) (Token, error) {
	decoded, status, err := a.requestToken(ctx, recoverPath, command)
	if err != nil {
		return Token{}, err
	}
	if status != http.StatusOK || !validCreateResponse(decoded, status) {
		return Token{}, ErrInvalidResponse
	}
	return Token{ExternalID: decoded.ExternalID, RawKey: decoded.RawKey}, nil
}

func (a *HTTPAdapter) requestToken(ctx context.Context, path string, command CreateTokenCommand) (createTokenResponse, int, error) {
	if a == nil || a.client == nil {
		return createTokenResponse{}, 0, ErrNotConfigured
	}
	command.IdempotencyKey = strings.TrimSpace(command.IdempotencyKey)
	command.UnaUserID = strings.TrimSpace(command.UnaUserID)
	command.Name = strings.TrimSpace(command.Name)
	if !validCreateCommand(command) {
		return createTokenResponse{}, 0, ErrInvalidRequest
	}
	payload, err := json.Marshal(createTokenRequest{
		OwnerUserID: a.ownerUserID,
		Name:        command.Name,
		Quota:       int(command.Quota),
		Status:      1,
	})
	if err != nil {
		return createTokenResponse{}, 0, ErrInvalidRequest
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return createTokenResponse{}, 0, ErrInvalidRequest
	}
	a.setHeaders(req)
	req.Header.Set("Idempotency-Key", command.IdempotencyKey)
	resp, err := a.client.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return createTokenResponse{}, 0, ctxErr
		}
		return createTokenResponse{}, 0, ErrUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusGone {
		expired, err := decodeRecoveryExpired(resp)
		if err != nil {
			return createTokenResponse{}, resp.StatusCode, err
		}
		return createTokenResponse{}, resp.StatusCode, expired
	}
	if mapped := mapStatus(resp.StatusCode); mapped != nil {
		return createTokenResponse{}, resp.StatusCode, mapped
	}
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return createTokenResponse{}, resp.StatusCode, ErrInvalidResponse
	}
	var decoded createTokenResponse
	if err := decodeStrictJSON(resp, &decoded); err != nil {
		return createTokenResponse{}, resp.StatusCode, ErrInvalidResponse
	}
	return decoded, resp.StatusCode, nil
}

func decodeRecoveryExpired(resp *http.Response) (*RecoveryExpiredError, error) {
	var decoded recoveryExpiredResponse
	if err := decodeStrictJSON(resp, &decoded); err != nil {
		return nil, ErrInvalidResponse
	}
	if decoded.ContractVersion != contractVersion || decoded.Error != "idempotency recovery expired" || decoded.ErrorCode != "UNA_TOKEN_RECOVERY_EXPIRED" || !validExternalID(decoded.ExternalID) {
		return nil, ErrInvalidResponse
	}
	return &RecoveryExpiredError{ExternalID: decoded.ExternalID}, nil
}

func (a *HTTPAdapter) DisableToken(ctx context.Context, externalID string) error {
	if a == nil || a.client == nil {
		return ErrNotConfigured
	}
	externalID = strings.TrimSpace(externalID)
	if !validExternalID(externalID) {
		return ErrInvalidRequest
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+createPath+"/"+externalID+"/disable", nil)
	if err != nil {
		return ErrInvalidRequest
	}
	a.setHeaders(req)
	resp, err := a.client.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return ErrUnavailable
	}
	defer resp.Body.Close()
	if mapped := mapStatus(resp.StatusCode); mapped != nil {
		return mapped
	}
	if resp.StatusCode != http.StatusOK {
		return ErrInvalidResponse
	}
	var decoded disableTokenResponse
	if err := decodeStrictJSON(resp, &decoded); err != nil {
		return ErrInvalidResponse
	}
	if decoded.ContractVersion != contractVersion || decoded.ExternalID != externalID || decoded.Status != "disabled" {
		return ErrInvalidResponse
	}
	return nil
}

func (a *HTTPAdapter) setHeaders(req *http.Request) {
	req.Header.Set("Authorization", "Bearer "+a.machineCredential)
	req.Header.Set("Accept", "application/json")
	if req.Body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
}

func normalizeBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return "", ErrInvalidRequest
	}
	if u.Path != "" && u.Path != "/" {
		return "", ErrInvalidRequest
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func validMachineCredential(value string) bool {
	if len(value) < 32 || strings.Contains(value, ",") {
		return false
	}
	for _, r := range value {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func validCreateCommand(command CreateTokenCommand) bool {
	if len(command.IdempotencyKey) < 8 || len(command.IdempotencyKey) > 128 || strings.ContainsAny(command.IdempotencyKey, "\r\n") {
		return false
	}
	if command.UnaUserID == "" || len(command.UnaUserID) > 128 || containsControl(command.UnaUserID) {
		return false
	}
	if command.Name == "" || len([]rune(command.Name)) > 50 || containsControl(command.Name) || command.Quota < 0 {
		return false
	}
	maxInt := uint64(^uint(0) >> 1)
	return uint64(command.Quota) <= maxInt
}

func containsControl(value string) bool {
	for _, r := range value {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func mapStatus(status int) error {
	switch status {
	case http.StatusBadRequest:
		return ErrInvalidRequest
	case http.StatusUnauthorized, http.StatusForbidden:
		return ErrUnauthorized
	case http.StatusNotFound:
		return ErrNotFound
	case http.StatusConflict:
		return ErrConflict
	case http.StatusGone:
		return ErrRecoveryExpired
	case http.StatusTooManyRequests:
		return ErrRateLimited
	default:
		if status >= 500 {
			return ErrUnavailable
		}
		return nil
	}
}

func decodeStrictJSON(resp *http.Response, target any) error {
	mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return ErrInvalidResponse
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody+1))
	if err != nil || len(body) == 0 || len(body) > maxResponseBody {
		return ErrInvalidResponse
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return ErrInvalidResponse
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return ErrInvalidResponse
	}
	return nil
}

func validCreateResponse(response createTokenResponse, status int) bool {
	if response.ContractVersion != contractVersion || !validExternalID(response.ExternalID) || !validRawKey(response.RawKey) {
		return false
	}
	if response.DisplayPrefix != response.RawKey[:12] || response.Last4 != response.RawKey[len(response.RawKey)-4:] {
		return false
	}
	return status == http.StatusOK && response.Replayed || status == http.StatusCreated && !response.Replayed
}

func validExternalID(value string) bool {
	if value == "" || value[0] == '0' {
		return false
	}
	parsed, err := strconv.ParseUint(value, 10, 64)
	if err != nil || parsed == 0 || value != strconv.FormatUint(parsed, 10) {
		return false
	}
	return parsed <= uint64(^uint(0)>>1)
}

func validRawKey(value string) bool {
	const prefix = "sk-una-"
	if len(value) != len(prefix)+rawKeyBodySize || !strings.HasPrefix(value, prefix) {
		return false
	}
	for _, r := range value[len(prefix):] {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

var _ Adapter = (*HTTPAdapter)(nil)
