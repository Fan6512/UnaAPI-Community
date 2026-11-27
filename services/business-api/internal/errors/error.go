// 本文件改写自 NewAPI relaykit/types/error.go，仅保留错误链、脱敏和 OpenAI 投影能力。
package errors

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

type ErrorCode string

const (
	ErrorCodeInvalidRequest            ErrorCode = "invalid_request"
	ErrorCodeUpstream                  ErrorCode = "upstream_error"
	ErrorCodeWalletInsufficientBalance ErrorCode = "wallet_insufficient_balance"
	ErrorCodeIdempotencyConflict       ErrorCode = "idempotency_conflict"
	ErrorCodeRateLimit                 ErrorCode = "rate_limit_exceeded"
)

type OpenAIError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Param   string `json:"param"`
	Code    any    `json:"code"`
}

type UnaError struct {
	Err        error
	RelayError any
	Code       ErrorCode
	StatusCode int
	Type       string
}

func (e *UnaError) Error() string {
	if e == nil {
		return ""
	}
	if e.Err == nil {
		return string(e.Code)
	}
	return e.Err.Error()
}
func (e *UnaError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}
func (e *UnaError) MaskSensitiveError() string {
	if e == nil {
		return ""
	}
	return MaskSensitive(e.Error())
}
func (e *UnaError) ToOpenAIError() OpenAIError {
	message := e.MaskSensitiveError()
	if message == "" {
		message = string(e.Code)
	}
	return OpenAIError{Message: message, Type: e.Type, Code: e.Code}
}

func New(err error, code ErrorCode, status int) *UnaError {
	var existing *UnaError
	if errors.As(err, &existing) {
		if existing.Code == "" {
			existing.Code = code
		}
		if existing.StatusCode == 0 {
			existing.StatusCode = status
		}
		return existing
	}
	if status == 0 {
		status = http.StatusInternalServerError
	}
	return &UnaError{Err: err, Code: code, StatusCode: status, Type: "una_error"}
}

var sensitivePatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._~+/=-]+`),
	regexp.MustCompile(`(?i)(sk-[A-Za-z0-9_-]{8})[A-Za-z0-9_-]+`),
	regexp.MustCompile(`(?i)(api[_-]?key\s*[:=]\s*)[^\s,;]+`),
	regexp.MustCompile(`(?i)(password|token|secret|private[_-]?key)\s*[:=]\s*[^\s,;]+`),
	regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)[^\s/@:]+:[^\s/@]+@`),
}

func MaskSensitive(value string) string {
	for _, pattern := range sensitivePatterns {
		value = pattern.ReplaceAllStringFunc(value, func(match string) string {
			if strings.Contains(match, "://") {
				prefixEnd := strings.Index(match, "://") + 3
				at := strings.LastIndex(match, "@")
				return match[:prefixEnd] + "[REDACTED]@" + match[at+1:]
			}
			idx := strings.IndexAny(match, ":=")
			if idx >= 0 {
				return match[:idx+1] + "[REDACTED]"
			}
			parts := strings.Fields(match)
			if len(parts) == 2 {
				return parts[0] + " [REDACTED]"
			}
			if strings.HasPrefix(strings.ToLower(match), "sk-") {
				return match[:11] + "[REDACTED]"
			}
			return "[REDACTED]"
		})
	}
	return value
}

func (e *UnaError) MarshalJSON() ([]byte, error) { return json.Marshal(e.ToOpenAIError()) }

func (e *UnaError) ErrorWithStatusCode() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("status_code=%d, %s", e.StatusCode, e.MaskSensitiveError())
}
