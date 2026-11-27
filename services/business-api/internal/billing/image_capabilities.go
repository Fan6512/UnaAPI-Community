package billing

import (
	"bytes"
	"encoding/json"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
)

var (
	imagePixelSize = regexp.MustCompile("^[1-9][0-9]{0,4}x[1-9][0-9]{0,4}$")
	imageTierSize  = regexp.MustCompile("^(1K|2K|4K)$")
	imageOption    = regexp.MustCompile("^[a-zA-Z0-9_-]{1,40}$")
	imageFormat    = regexp.MustCompile("^(png|jpeg|webp)$")
)

var imageCapabilityFields = []string{
	"version", "operation", "request_profile", "size_mode", "default_size", "allowed_sizes", "custom_size",
	"max_n", "streaming", "quality_values", "style_values", "output_formats", "supports_watermark", "rules_source", "confirmed",
}

var imageDimensionFields = []string{"min_width", "max_width", "min_height", "max_height", "step"}

func trimImageValue(s string) string {
	// Match JavaScript String.trim() in the Admin schema.
	return strings.Trim(s, "\t\n\v\f\r \u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000\ufeff")
}

// validateImageEvidence checks declarations at mapping write boundaries. Old
// evidence without image_capabilities keeps its existing interpretation.
func (m ChannelMapping) validateImageEvidence() error {
	if m.HasImageAdapterAttestation() && !m.verifiedImageAdapter() {
		return ErrValidation
	}
	raw := m.imageCapabilities()
	if raw == nil {
		return nil
	}
	if _, err := m.ImageEvidencePricingRevision(); err != nil {
		return err
	}
	confirmed, err := validateImageCapabilities(raw)
	if err != nil {
		return err
	}
	c, err := decodeFixedImageContract(m.VerificationEvidence)
	if err != nil || c.Scope != "real" || c.EffectiveUntil != nil || c.ChannelID != m.ChannelID || c.UpstreamModel != m.UpstreamModel || c.ValidateWriteSources() != nil {
		return ErrValidation
	}
	switch c.State {
	case "planned":
		if m.Status != MappingDisabled {
			return ErrValidation
		}
		err = c.validateFields()
	case "confirmed":
		if !confirmed {
			return ErrValidation
		}
		err = c.Validate()
	default:
		err = ErrValidation
	}
	return err
}

func (m ChannelMapping) imageCapabilities() json.RawMessage {
	var envelope map[string]json.RawMessage
	_ = json.Unmarshal(m.VerificationEvidence, &envelope)
	return envelope["image_capabilities"]
}

func (m ChannelMapping) DeclaresImageCapabilities() bool {
	return m.imageCapabilities() != nil
}

// ImageEvidencePricingRevision reads the optional price identity attached by onboarding.
func (m ChannelMapping) ImageEvidencePricingRevision() (uint64, error) {
	var envelope map[string]json.RawMessage
	if json.Unmarshal(m.VerificationEvidence, &envelope) != nil {
		return 0, ErrValidation
	}
	raw, exists := envelope["pricing_revision"]
	if !exists {
		return 0, nil
	}
	var revision uint64
	if json.Unmarshal(raw, &revision) != nil || revision == 0 {
		return 0, ErrValidation
	}
	return revision, nil
}

func (m ChannelMapping) SameImageDeclaration(other ChannelMapping) bool {
	var before, after map[string]any
	return json.Unmarshal(m.imageCapabilities(), &before) == nil &&
		json.Unmarshal(other.imageCapabilities(), &after) == nil && reflect.DeepEqual(before, after)
}

// ImageProtocolRunnable preserves legacy OpenAI contracts and gates new profiles on release evidence.
func (m ChannelMapping) ImageProtocolRunnable() bool {
	if m.HasImageAdapterAttestation() {
		return m.verifiedImageAdapter()
	}
	raw := m.imageCapabilities()
	if raw == nil {
		return true
	}
	// A declared but unconfirmed contract is a candidate, never a legacy mapping.
	if contract, err := decodeFixedImageContract(m.VerificationEvidence); err == nil && contract.State == "planned" {
		return false
	}
	var declared struct {
		Profile string `json:"request_profile"`
	}
	return json.Unmarshal(raw, &declared) == nil && declared.Profile == "openai_images"
}

// ImageConfigurationOnly identifies disabled declarations with no runtime mapping identity.
func (m ChannelMapping) ImageConfigurationOnly() bool {
	return m.Status == MappingDisabled && m.NewAPIChannelID == nil && m.DeclaresImageCapabilities()
}

func (m ChannelMapping) HasPlannedImageContract() bool {
	c, err := decodeFixedImageContract(m.VerificationEvidence)
	return err == nil && c.State == "planned"
}

// PlannedImageContract validates identity and known fixed-price facts without
// making incomplete evidence usable by admission, mirroring or billing.
func (m ChannelMapping) PlannedImageContract() (FixedImageContract, error) {
	c, err := decodeFixedImageContract(m.VerificationEvidence)
	if err != nil || c.State != "planned" || c.Scope != "real" || c.EffectiveUntil != nil ||
		c.ChannelID != m.ChannelID || c.UpstreamModel != m.UpstreamModel || c.ValidateWriteSources() != nil {
		return c, ErrValidation
	}
	return c, c.validateFields()
}

func decodeImageFields(raw json.RawMessage, keys []string, dst any) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || len(fields) != len(keys) {
		return false
	}
	for _, key := range keys {
		value, ok := fields[key]
		if !ok || (key != "default_size" && key != "custom_size" && bytes.Equal(value, []byte("null"))) {
			return false
		}
	}
	return json.Unmarshal(raw, dst) == nil
}

func validateImageCapabilities(raw json.RawMessage) (bool, error) {
	var c struct {
		Version     float64         `json:"version"`
		Operation   string          `json:"operation"`
		Profile     string          `json:"request_profile"`
		SizeMode    string          `json:"size_mode"`
		DefaultSize *string         `json:"default_size"`
		Sizes       []string        `json:"allowed_sizes"`
		Custom      json.RawMessage `json:"custom_size"`
		MaxN        float64         `json:"max_n"`
		Streaming   bool            `json:"streaming"`
		Quality     []string        `json:"quality_values"`
		Style       []string        `json:"style_values"`
		Formats     []string        `json:"output_formats"`
		Watermark   bool            `json:"supports_watermark"`
		RulesSource string          `json:"rules_source"`
		Confirmed   bool            `json:"confirmed"`
	}
	if !decodeImageFields(raw, imageCapabilityFields, &c) || c.Version != 1 || c.Operation != "generation" || c.MaxN != 1 || c.Streaming {
		return false, ErrValidation
	}
	switch c.Profile {
	case "openai_images", "ark_images", "siliconflow_images", "openai_chat_images":
	default:
		return false, ErrValidation
	}
	source := trimImageValue(c.RulesSource)
	if len(utf16.Encode([]rune(source))) > 500 || (c.Confirmed && source == "") {
		return false, ErrValidation
	}
	for _, list := range []struct {
		values  []string
		max     int
		pattern *regexp.Regexp
		trim    bool
	}{
		{c.Quality, 16, imageOption, true},
		{c.Style, 16, imageOption, true},
		{c.Formats, 3, imageFormat, false},
	} {
		if !validImageOptions(list.values, list.max, list.pattern, list.trim) {
			return false, ErrValidation
		}
	}

	size := ""
	if c.DefaultSize != nil {
		size = trimImageValue(*c.DefaultSize)
		if size != "auto" && !imagePixelSize.MatchString(size) && !imageTierSize.MatchString(size) {
			return false, ErrValidation
		}
	}
	custom := !bytes.Equal(c.Custom, []byte("null"))
	// Chat image providers have no verified explicit size or optional image parameters.
	if c.Profile == "openai_chat_images" && (c.SizeMode != "provider_default" || c.DefaultSize != nil ||
		len(c.Sizes) != 0 || custom || len(c.Quality) != 0 || len(c.Style) != 0 || len(c.Formats) != 0 || c.Watermark) {
		return false, ErrValidation
	}
	switch c.SizeMode {
	case "provider_default":
		if len(c.Sizes) != 0 || custom {
			return false, ErrValidation
		}
	case "choices", "tiers":
		pattern := imagePixelSize
		if c.SizeMode == "tiers" {
			pattern = imageTierSize
		}
		if custom || !validImageOptions(c.Sizes, 32, pattern, true) {
			return false, ErrValidation
		}
		found := false
		for _, option := range c.Sizes {
			found = found || trimImageValue(option) == size
		}
		if !found {
			return false, ErrValidation
		}
	case "custom_range":
		if !custom || len(c.Sizes) != 0 || !validImageDimensions(c.Custom, size) {
			return false, ErrValidation
		}
	default:
		return false, ErrValidation
	}
	return c.Confirmed, nil
}

func validImageOptions(values []string, max int, pattern *regexp.Regexp, trim bool) bool {
	if len(values) > max {
		return false
	}
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		if trim {
			value = trimImageValue(value)
		}
		if !pattern.MatchString(value) || seen[value] {
			return false
		}
		seen[value] = true
	}
	return true
}

func validImageDimensions(raw json.RawMessage, defaultSize string) bool {
	var d map[string]float64
	if !decodeImageFields(raw, imageDimensionFields, &d) {
		return false
	}
	for _, field := range imageDimensionFields {
		minimum, maximum := 64.0, 16384.0
		if field == "step" {
			minimum, maximum = 1, 4096
		}
		value := d[field]
		if value < minimum || value > maximum || value != float64(int(value)) {
			return false
		}
	}
	step := int(d["step"])
	minW, maxW := int(d["min_width"]), int(d["max_width"])
	minH, maxH := int(d["min_height"]), int(d["max_height"])
	if minW > maxW || minH > maxH || (maxW-minW)%step != 0 || (maxH-minH)%step != 0 {
		return false
	}
	if defaultSize == "" {
		return true
	}
	if !imagePixelSize.MatchString(defaultSize) {
		return false
	}
	width, height, _ := strings.Cut(defaultSize, "x")
	w, _ := strconv.Atoi(width)
	h, _ := strconv.Atoi(height)
	return w >= minW && w <= maxW && h >= minH && h <= maxH && (w-minW)%step == 0 && (h-minH)%step == 0
}
