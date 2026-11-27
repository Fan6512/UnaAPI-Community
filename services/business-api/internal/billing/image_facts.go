package billing

import "regexp"

func ImageOperation(path string) string {
	switch path {
	case "/v1/images/generations":
		return "generation"
	case "/v1/images/edits":
		return "edit"
	default:
		return ""
	}
}

// ImageFacts are observations, never a billable quantity or a price contract.
type ImageFacts struct {
	OutputSizes      []string `json:"output_sizes,omitempty"`
	OutputSpecSource string   `json:"output_spec_source,omitempty"`
	ObservedItems    *int64   `json:"observed_items,omitempty"`
	PromptTokens     *int64   `json:"prompt_tokens,omitempty"`
	CompletionTokens *int64   `json:"completion_tokens,omitempty"`
	SubmittedCount   *int64   `json:"submitted_count,omitempty"`
	Version          int      `json:"version"`
	Operation        string   `json:"operation"`
	RequestedCount   int64    `json:"requested_count"`
	RequestedSize    string   `json:"requested_size,omitempty"`
	ResponseFormat   string   `json:"response_format,omitempty"`
	OutputFormat     string   `json:"output_format,omitempty"`
	PromptExtend     *bool    `json:"prompt_extend,omitempty"`
	Watermark        *bool    `json:"watermark,omitempty"`
	DeclaredCount    *int64   `json:"declared_count,omitempty"`
	OutputCount      *int64   `json:"output_count,omitempty"`
	Source           string   `json:"source"`
	State            string   `json:"state"`
	Reason           string   `json:"reason,omitempty"`
	Submission       string   `json:"submission"`
}

var imageSize = regexp.MustCompile(`^(auto|[1-9][0-9]{0,4}x[1-9][0-9]{0,4}|[124][kK])$`)

func (f *ImageFacts) Validate() error {
	if f == nil {
		return nil
	}
	if len(f.OutputSizes) > 128 {
		return ErrValidation
	}
	for _, size := range f.OutputSizes {
		if !imageSize.MatchString(size) {
			return ErrValidation
		}
	}
	if f.OutputSpecSource != "" && f.OutputSpecSource != "decoded_payload" {
		return ErrValidation
	}
	if f.Version != 1 || (f.Operation != "generation" && f.Operation != "edit") || f.RequestedCount < 1 || f.RequestedCount > 128 {
		return ErrValidation
	}
	if f.RequestedSize != "" && !imageSize.MatchString(f.RequestedSize) {
		return ErrValidation
	}
	if f.ResponseFormat != "" && f.ResponseFormat != "url" && f.ResponseFormat != "b64_json" {
		return ErrValidation
	}
	if f.OutputFormat != "" && f.OutputFormat != "png" && f.OutputFormat != "jpeg" && f.OutputFormat != "webp" {
		return ErrValidation
	}
	for _, n := range []*int64{f.DeclaredCount, f.OutputCount, f.PromptTokens, f.CompletionTokens, f.SubmittedCount, f.ObservedItems} {
		if n != nil && (*n < 0 || *n > 2147483647) {
			return ErrValidation
		}
	}
	if f.Source != "response_data" && f.Source != "none" {
		return ErrValidation
	}
	switch f.State {
	case "complete", "missing", "incomplete", "conflict", "unknown":
	default:
		return ErrValidation
	}
	switch f.Reason {
	case "", "count_mismatch", "invalid_payload", "missing_data", "submit_unknown", "upstream_error", "invalid_usage", "stream_unverified", "ambiguous_encoding":
	default:
		return ErrValidation
	}
	switch f.Submission {
	case "submitted", "responded", "unknown":
	default:
		return ErrValidation
	}
	return nil
}
