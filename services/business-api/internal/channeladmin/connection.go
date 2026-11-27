package channeladmin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var (
	ErrInvalidTarget                 = errors.New("channel target is invalid")
	ErrTargetForbidden               = errors.New("channel target is forbidden")
	ErrConnectionFailed              = errors.New("channel connection test failed")
	ErrModelDiscoveryDenied          = errors.New("upstream denied model discovery")
	ErrModelDiscoveryUnavailable     = errors.New("model discovery is unavailable")
	ErrModelDiscoveryInvalidResponse = errors.New("upstream returned an invalid model discovery response")
	ErrUpstreamModelMissing          = errors.New("upstream model is unavailable")
)

const maxModelsResponseBytes = 1 << 20

type Resolver interface {
	LookupIPAddr(context.Context, string) ([]net.IPAddr, error)
}

type DialContextFunc func(context.Context, string, string) (net.Conn, error)

// TargetPolicy 在实际拨号前完成可选域名白名单、DNS 与 IP 校验，并把连接固定到已验证地址。
type TargetPolicy struct {
	AllowedHosts []string
	Resolver     Resolver
	DialContext  DialContextFunc
	AllowHTTP    bool
}

// ConnectionResult 只返回非敏感探测结果，不包含响应正文或凭据。
type ConnectionResult struct {
	StatusCode int   `json:"status_code"`
	LatencyMS  int64 `json:"latency_ms"`
}

type ConnectionTester struct {
	Policy  TargetPolicy
	Timeout time.Duration
}

// ValidateTarget 只校验 URL 语法和可选主机白名单，不执行网络请求。
func (p TargetPolicy) ValidateTarget(raw string) (string, error) {
	target, err := normalizeTarget(raw, p.AllowHTTP)
	if err != nil {
		return "", err
	}
	if !hostAllowed(target.Hostname(), p.AllowedHosts) {
		return "", ErrTargetForbidden
	}
	return target.String(), nil
}
func (p TargetPolicy) Client(ctx context.Context, raw string, timeout time.Duration) (*http.Client, *url.URL, error) {
	target, err := normalizeTarget(raw, p.AllowHTTP)
	if err != nil {
		return nil, nil, err
	}
	if !hostAllowed(target.Hostname(), p.AllowedHosts) {
		return nil, nil, ErrTargetForbidden
	}
	resolver := p.Resolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	addresses, err := resolver.LookupIPAddr(ctx, target.Hostname())
	if err != nil || len(addresses) == 0 {
		return nil, nil, ErrTargetForbidden
	}
	validated := make([]netip.Addr, 0, len(addresses))
	for _, value := range addresses {
		address, ok := netip.AddrFromSlice(value.IP)
		if !ok || !safePublicAddress(address.Unmap()) {
			return nil, nil, ErrTargetForbidden
		}
		validated = append(validated, address.Unmap())
	}
	port := target.Port()
	if port == "" {
		if target.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	dial := p.DialContext
	if dial == nil {
		base := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
		dial = base.DialContext
	}
	pinned := validated[0]
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dial(ctx, network, net.JoinHostPort(pinned.String(), port))
		},
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		IdleConnTimeout:       30 * time.Second,
		MaxIdleConns:          4,
		MaxIdleConnsPerHost:   2,
	}
	client := &http.Client{
		Transport:     transport,
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return client, target, nil
}

// Test 使用受限 GET 探测渠道；错误始终折叠为稳定哨兵，避免泄露 URL、正文或凭据。
func (t ConnectionTester) Test(ctx context.Context, rawTarget, credential string) (ConnectionResult, error) {
	result, _, err := t.requestModels(ctx, rawTarget, credential)
	return result, err
}

func (t ConnectionTester) ListModels(ctx context.Context, rawTarget, credential string) ([]string, error) {
	_, models, err := t.requestModels(ctx, rawTarget, credential)
	return models, err
}

func (t ConnectionTester) requestModels(ctx context.Context, rawTarget, credential string) (ConnectionResult, []string, error) {
	credential = strings.TrimSpace(credential)
	if credential == "" {
		return ConnectionResult{}, nil, ErrCredentialMissing
	}
	timeout := t.Timeout
	if timeout <= 0 || timeout > 10*time.Second {
		timeout = 3 * time.Second
	}
	client, target, err := t.Policy.Client(ctx, rawTarget, timeout)
	if err != nil {
		return ConnectionResult{}, nil, err
	}
	// Only the OpenAI-compatible discovery contract is supported. Other base
	// paths can still be used for inference through their existing relay.
	switch target.Path {
	case "", "/v1":
		target.Path = "/v1/models"
	default:
		return ConnectionResult{}, nil, ErrModelDiscoveryUnavailable
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return ConnectionResult{}, nil, ErrConnectionFailed
	}
	request.Header.Set("Authorization", "Bearer "+credential)
	request.Header.Set("Accept", "application/json")
	started := time.Now()
	response, err := client.Do(request)
	if err != nil {
		return ConnectionResult{}, nil, ErrConnectionFailed
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return ConnectionResult{}, nil, ErrModelDiscoveryDenied
	case http.StatusNoContent, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return ConnectionResult{}, nil, ErrModelDiscoveryUnavailable
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return ConnectionResult{}, nil, ErrConnectionFailed
	}
	body, readErr := io.ReadAll(io.LimitReader(response.Body, maxModelsResponseBytes+1))
	if readErr != nil || len(body) > maxModelsResponseBytes {
		return ConnectionResult{}, nil, ErrConnectionFailed
	}
	result := ConnectionResult{StatusCode: response.StatusCode, LatencyMS: time.Since(started).Milliseconds()}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || payload.Data == nil {
		return ConnectionResult{}, nil, ErrModelDiscoveryInvalidResponse
	}
	models := make([]string, 0, len(payload.Data))
	for _, item := range payload.Data {
		if id := strings.TrimSpace(item.ID); id != "" {
			models = append(models, id)
		}
	}
	return result, models, nil
}

func normalizeTarget(raw string, allowHTTP bool) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 500 {
		return nil, ErrInvalidTarget
	}
	target, err := url.Parse(raw)
	if err != nil || target.Hostname() == "" || target.User != nil || target.RawQuery != "" || target.Fragment != "" {
		return nil, ErrInvalidTarget
	}
	if target.Scheme != "https" && !(allowHTTP && target.Scheme == "http") {
		return nil, ErrInvalidTarget
	}
	if target.Port() != "" {
		port, err := strconv.Atoi(target.Port())
		if err != nil || port < 1 || port > 65535 {
			return nil, ErrInvalidTarget
		}
		if target.Scheme == "https" && port != 443 || target.Scheme == "http" && port != 80 {
			return nil, ErrTargetForbidden
		}
	}
	target.Path = strings.TrimRight(target.Path, "/")
	target.RawPath = ""
	return target, nil
}

func hostAllowed(host string, patterns []string) bool {
	// 未配置白名单时允许任意公网主机；Client 仍会在解析后拒绝私网和保留地址。
	if len(patterns) == 0 {
		return true
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, raw := range patterns {
		pattern := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(raw), "."))
		if pattern == host {
			return true
		}
		if strings.HasPrefix(pattern, "*.") {
			suffix := strings.TrimPrefix(pattern, "*")
			if strings.HasSuffix(host, suffix) && host != strings.TrimPrefix(suffix, ".") {
				return true
			}
		}
	}
	return false
}

func safePublicAddress(address netip.Addr) bool {
	if !address.IsValid() || address.IsPrivate() || address.IsLoopback() || address.IsUnspecified() || address.IsMulticast() || address.IsLinkLocalUnicast() || address.IsLinkLocalMulticast() {
		return false
	}
	blocked := []netip.Prefix{
		netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001:db8::/32"),
	}
	for _, prefix := range blocked {
		if prefix.Contains(address) {
			return false
		}
	}
	return true
}
