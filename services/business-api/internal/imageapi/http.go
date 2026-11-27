package imageapi

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

// ProviderResult separates the supplier's charge fact from its image result.
// Only a trusted fixture adapter may assert charged or free with an exact ID.
type ProviderResult struct {
	RequestID string
	Decision  string
	Image     json.RawMessage
}

type Provider interface {
	Generate(context.Context, string, json.RawMessage) (ProviderResult, error)
}

// Authenticate resolves the actual credential, never caller identity headers.
type Handler struct {
	Service      *Service
	Provider     Provider
	Authenticate func(*http.Request) (userID, keyID string, err error)
	Pricing      func(context.Context, string) (billing.AdminPricingView, error)
}

type publicRecord struct {
	RequestID string `json:"request_id"`
	State     string `json:"state"`
}

type imageInput struct {
	Model          string `json:"model"`
	Prompt         string `json:"prompt"`
	N              *int   `json:"n,omitempty"`
	Size           string `json:"size,omitempty"`
	ResponseFormat string `json:"response_format,omitempty"`
	Watermark      *bool  `json:"watermark,omitempty"`
	PromptExtend   *bool  `json:"prompt_extend,omitempty"`
}

func decodeImageInput(body []byte) (imageInput, error) {
	var input imageInput
	d := json.NewDecoder(strings.NewReader(string(body)))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return input, ErrValidation
	}
	fields := make(map[string]json.RawMessage)
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return input, ErrValidation
		}
		name, ok := key.(string)
		var value json.RawMessage
		if !ok || fields[name] != nil || d.Decode(&value) != nil || string(value) == "null" {
			return input, ErrValidation
		}
		switch name {
		case "model", "prompt", "n", "size", "response_format", "watermark", "prompt_extend":
			fields[name] = value
		default:
			return input, ErrValidation
		}
	}
	if _, err := d.Token(); err != nil || d.Decode(new(any)) != io.EOF || json.Unmarshal(body, &input) != nil ||
		input.Model == "" || len(input.Model) > 100 || strings.TrimSpace(input.Model) != input.Model ||
		strings.TrimSpace(input.Prompt) == "" || input.N != nil && *input.N != 1 ||
		fields["size"] != nil && (input.Size == "" || len(input.Size) > 11) ||
		fields["response_format"] != nil && input.ResponseFormat != "url" && input.ResponseFormat != "b64_json" {
		return input, ErrValidation
	}
	return input, nil
}

func (input imageInput) normalized(size string) []byte {
	one := 1
	body, _ := json.Marshal(imageInput{Model: input.Model, Prompt: input.Prompt, N: &one, Size: size})
	return body
}

func (h Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Path != "/v1/images/generations" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	user, key, err := h.Authenticate(r)
	if err != nil {
		http.Error(w, "invalid API key", http.StatusUnauthorized)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	input, err := decodeImageInput(body)
	if err != nil || !h.Service.commercial && input.Size != "" {
		http.Error(w, "unsupported image parameters", http.StatusBadRequest)
		return
	}
	digest := sha256.Sum256(body)
	bodyDigest := hex.EncodeToString(digest[:])
	id := r.Header.Get("Idempotency-Key")
	if id == "" && h.Service.commercial {
		id, err = billing.NewID()
		if err != nil {
			http.Error(w, "request identity unavailable", http.StatusServiceUnavailable)
			return
		}
	}
	if len(r.Header.Values("Idempotency-Key")) > 1 || !validHex(id, 32) {
		http.Error(w, "invalid idempotency key", http.StatusBadRequest)
		return
	}
	if h.Service.commercial && r.Header.Get("X-Una-Image-Replay-Only") == "1" {
		record, readErr := h.Service.Get(r.Context(), id)
		switch {
		case errors.Is(readErr, sql.ErrNoRows):
			http.Error(w, "insufficient balance", http.StatusPaymentRequired)
		case readErr != nil:
			http.Error(w, "request unavailable", http.StatusServiceUnavailable)
		case record.UserID != user || record.KeyID != key || record.BodyDigest != bodyDigest || record.Model != input.Model || record.Fixed == nil:
			http.Error(w, "reservation rejected", http.StatusConflict)
		default:
			if record.State == "reserved" || record.State == "hold" && len(record.Result) == 0 {
				w.Header().Set("X-Una-Request-ID", id)
				w.WriteHeader(http.StatusAccepted)
			}
			writeResult(w, record)
		}
		return
	}
	var record Record
	if h.Pricing != nil {
		var pricing billing.AdminPricingView
		existing, priceErr := h.Service.Get(r.Context(), id)
		if priceErr == nil && existing.Model == input.Model && existing.FrozenPricing != nil {
			pricing = *existing.FrozenPricing
		} else if errors.Is(priceErr, sql.ErrNoRows) {
			pricing, priceErr = h.Pricing(r.Context(), input.Model)
		} else if priceErr == nil {
			priceErr = ErrConflict
		}
		if priceErr != nil {
			http.Error(w, "image price unavailable", http.StatusServiceUnavailable)
			return
		}
		record, err = h.Service.reserve(r.Context(), user, key, id, bodyDigest, input.Model, &pricing, input)
	} else {
		record, err = h.Service.Reserve(r.Context(), user, key, id, bodyDigest, input.Model)
	}
	if err != nil {
		status := http.StatusServiceUnavailable
		switch {
		case errors.Is(err, wallet.ErrInsufficientBalance):
			status = http.StatusPaymentRequired
		case errors.Is(err, ErrValidation):
			status = http.StatusBadRequest
		case errors.Is(err, ErrConflict):
			status = http.StatusConflict
		case errors.Is(err, sql.ErrNoRows):
			status = http.StatusForbidden
		}
		http.Error(w, "reservation rejected", status)
		return
	}
	if record.Fixed != nil && record.Fixed.Execution != nil {
		body = input.normalized(record.Fixed.Execution.Size)
		digest := sha256.Sum256(body)
		if hex.EncodeToString(digest[:]) != record.Fixed.ParametersDigest {
			http.Error(w, "reservation parameters unavailable", http.StatusConflict)
			return
		}
	}
	w.Header().Set("X-Una-Request-ID", id)
	claimed, err := h.Service.Claim(r.Context(), id)
	if err != nil {
		http.Error(w, "claim unavailable", http.StatusServiceUnavailable)
		return
	}
	if !claimed {
		record, err = h.Service.Get(r.Context(), id)
		if err != nil {
			http.Error(w, "request unavailable", http.StatusServiceUnavailable)
			return
		}
		if record.State == "charged" || record.State == "released" || len(record.Result) > 0 {
			writeResult(w, record)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(publicRecord{record.RequestID, record.State})
		return
	}
	// Persisted HOLD precedes I/O. Cancellation, crash and ambiguous errors keep it.
	result, err := h.Provider.Generate(context.WithValue(r.Context(), imageBindingContextKey{}, record.Fixed), id, body)
	if err == nil && result.RequestID == id && result.Decision == "pending" && json.Valid(result.Image) {
		persistCtx, stop := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Second)
		defer stop()
		err = h.Service.SavePendingResult(persistCtx, id, result.Image)
		if err != nil {
			http.Error(w, "result persistence pending", http.StatusServiceUnavailable)
			return
		}
		record, err = h.Service.Get(r.Context(), id)
		if err != nil {
			http.Error(w, "request unavailable", http.StatusServiceUnavailable)
			return
		}
		writeResult(w, record)
		return
	}
	if err != nil || result.RequestID != id || (result.Decision != "charged" && result.Decision != "free") || (len(result.Image) > 0 && !json.Valid(result.Image)) {
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]string{"request_id": id, "state": "hold"})
		return
	}
	record, err = h.Service.ResolveResult(r.Context(), id, result.RequestID, result.Decision == "charged", result.Image)
	if err != nil {
		http.Error(w, "resolution pending", http.StatusServiceUnavailable)
		return
	}
	writeResult(w, record)
}

func writeResult(w http.ResponseWriter, record Record) {
	w.Header().Set("X-Una-Request-ID", record.RequestID)
	// A cancelled, never-submitted commercial request is not a successful image.
	// Preserve the response semantics of historical provider-confirmed releases.
	if record.State == "released" && record.Fixed != nil && record.ForkRequestID == "" &&
		record.ProviderRequestID == "" && len(record.Result) == 0 {
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{
			"message": "image request cancelled before upstream submission; funds released",
			"type": "invalid_request_error", "code": "image_request_cancelled",
		}})
		return
	}
	if len(record.Result) > 0 {
		_, _ = w.Write(record.Result)
		return
	}
	_ = json.NewEncoder(w).Encode(publicRecord{record.RequestID, record.State})
}
