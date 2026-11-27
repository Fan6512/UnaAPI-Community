package captcha

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type TurnstileConfig struct {
	Secret           string
	VerifyURL        string
	AllowedHostnames []string
	Timeout          time.Duration
}

type TurnstileProvider struct {
	secret    string
	verifyURL string
	hostnames map[string]struct{}
	client    *http.Client
}

type turnstileResponse struct {
	Success  bool     `json:"success"`
	Hostname string   `json:"hostname"`
	Action   string   `json:"action"`
	Errors   []string `json:"error-codes"`
}

func NewTurnstileProvider(config TurnstileConfig) (*TurnstileProvider, error) {
	if strings.TrimSpace(config.Secret) == "" {
		return nil, errors.New("CAPTCHA_SECRET is required")
	}
	if config.VerifyURL == "" {
		config.VerifyURL = "https://challenges.cloudflare.com/turnstile/v0/siteverify"
	}
	parsed, err := url.Parse(config.VerifyURL)
	if err != nil || parsed.Scheme != "https" && parsed.Scheme != "http" || parsed.Host == "" {
		return nil, errors.New("invalid CAPTCHA_VERIFY_URL")
	}
	if config.Timeout <= 0 {
		config.Timeout = 5 * time.Second
	}
	hostnames := make(map[string]struct{}, len(config.AllowedHostnames))
	for _, hostname := range config.AllowedHostnames {
		if value := strings.ToLower(strings.TrimSpace(hostname)); value != "" {
			hostnames[value] = struct{}{}
		}
	}
	return &TurnstileProvider{secret: config.Secret, verifyURL: parsed.String(), hostnames: hostnames, client: &http.Client{Timeout: config.Timeout}}, nil
}

func (p *TurnstileProvider) Verify(ctx context.Context, token, remoteIP, action, idempotencyKey string) error {
	token = strings.TrimSpace(token)
	if token == "" || len(token) > 4096 || (action != "login" && action != "register") {
		return ErrVerificationFailed
	}
	form := url.Values{"secret": {p.secret}, "response": {token}}
	if value := strings.TrimSpace(remoteIP); value != "" {
		form.Set("remoteip", value)
	}
	if value := strings.TrimSpace(idempotencyKey); value != "" && len(value) <= 64 {
		form.Set("idempotency_key", value)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, p.verifyURL, strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("create captcha request: %w", err)
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := p.client.Do(request)
	if err != nil {
		return fmt.Errorf("verify captcha: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return ErrVerificationFailed
	}
	var result turnstileResponse
	decoder := json.NewDecoder(io.LimitReader(response.Body, 64<<10))
	if err := decoder.Decode(&result); err != nil {
		return ErrVerificationFailed
	}
	if !result.Success || result.Action != action {
		return ErrVerificationFailed
	}
	if len(p.hostnames) > 0 {
		if _, ok := p.hostnames[strings.ToLower(strings.TrimSpace(result.Hostname))]; !ok {
			return ErrVerificationFailed
		}
	}
	return nil
}
