package channeladmin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
)

const (
	defaultPageSize = 20
	maxPageSize     = 100
	maxSecretLength = 8192
)

type Service struct {
	repo    Repository
	keyring secretbox.Keyring
	tester  ConnectionTester
	now     func() time.Time
}

func NewService(repo Repository, keyring secretbox.Keyring, tester ConnectionTester) (*Service, error) {
	if repo == nil || keyring.CurrentVersion() == "" {
		return nil, errors.New("channel admin repository and keyring are required")
	}
	return &Service{repo: repo, keyring: keyring, tester: tester, now: func() time.Time { return time.Now().UTC() }}, nil
}

func (s *Service) List(ctx context.Context, query ChannelQuery) (ChannelPage, error) {
	query.Search, query.Provider, query.Status = strings.TrimSpace(query.Search), strings.TrimSpace(query.Provider), strings.TrimSpace(query.Status)
	if query.Page <= 0 {
		query.Page = 1
	}
	if query.PageSize <= 0 {
		query.PageSize = defaultPageSize
	}
	if query.PageSize > maxPageSize || len(query.Search) > 100 || len(query.Provider) > 50 || (query.Status != "" && query.Status != "active" && query.Status != "disabled") {
		return ChannelPage{}, ErrValidation
	}
	return s.repo.ListChannels(ctx, query)
}

func (s *Service) Get(ctx context.Context, id string) (Channel, error) {
	if !validID(id) {
		return Channel{}, ErrValidation
	}
	return s.repo.GetChannel(ctx, id)
}

func (s *Service) Create(ctx context.Context, actor Actor, input ChannelInput, credential, reason, idempotencyKey string) (Channel, error) {
	if err := validateWrite(actor, reason, idempotencyKey); err != nil {
		return Channel{}, err
	}
	normalized, err := s.normalizeInput(input)
	if err != nil {
		return Channel{}, err
	}
	id, err := billing.NewID()
	if err != nil {
		return Channel{}, err
	}
	plaintext, envelope, metadata, err := s.sealCredential(id, credential, actor.UserID, 1)
	if plaintext != nil {
		clear(plaintext)
	}
	if err != nil {
		return Channel{}, err
	}
	now := s.now()
	actorID := actor.UserID
	channel := Channel{ID: id, Name: normalized.Name, Provider: normalized.Provider, AdapterType: normalized.AdapterType, BaseURL: normalized.BaseURL, Region: normalized.Region, Settings: normalized.Settings, DefaultPriority: normalized.DefaultPriority, DefaultWeight: normalized.DefaultWeight, Status: normalized.Status, DesiredVersion: 1, CreatedBy: &actorID, CreatedAt: now, UpdatedAt: now}
	metadata.CreatedAt, metadata.UpdatedAt = now, now
	hash, err := mutationHash("channel.create", map[string]any{"input": normalized, "credential_fingerprint": metadata.SecretFingerprint})
	if err != nil {
		return Channel{}, err
	}
	return s.repo.ApplyChannelMutation(ctx, ChannelMutation{Kind: "create", Channel: channel, Envelope: &envelope, Credential: &metadata, Actor: actor, Reason: strings.TrimSpace(reason), IdempotencyKey: strings.TrimSpace(idempotencyKey), RequestHash: hash, At: now})
}

func (s *Service) Update(ctx context.Context, actor Actor, id string, expectedVersion uint64, input ChannelInput, reason, idempotencyKey string) (Channel, error) {
	if err := validateWrite(actor, reason, idempotencyKey); err != nil {
		return Channel{}, err
	}
	if !validID(id) || expectedVersion == 0 {
		return Channel{}, ErrValidation
	}
	normalized, err := s.normalizeInput(input)
	if err != nil {
		return Channel{}, err
	}
	channel := Channel{ID: id, Name: normalized.Name, Provider: normalized.Provider, AdapterType: normalized.AdapterType, BaseURL: normalized.BaseURL, Region: normalized.Region, Settings: normalized.Settings, DefaultPriority: normalized.DefaultPriority, DefaultWeight: normalized.DefaultWeight, Status: normalized.Status}
	hash, err := mutationHash("channel.update", map[string]any{"channel": channel, "expected_version": expectedVersion})
	if err != nil {
		return Channel{}, err
	}
	return s.repo.ApplyChannelMutation(ctx, ChannelMutation{Kind: "update", Channel: channel, ExpectedVersion: expectedVersion, Actor: actor, Reason: strings.TrimSpace(reason), IdempotencyKey: strings.TrimSpace(idempotencyKey), RequestHash: hash, At: s.now()})
}

func (s *Service) RotateCredential(ctx context.Context, actor Actor, id string, expectedCredentialVersion uint64, credential, reason, idempotencyKey string) (Channel, error) {
	if err := validateWrite(actor, reason, idempotencyKey); err != nil {
		return Channel{}, err
	}
	if !validID(id) || expectedCredentialVersion == 0 {
		return Channel{}, ErrValidation
	}
	plaintext, envelope, metadata, err := s.sealCredential(id, credential, actor.UserID, expectedCredentialVersion+1)
	if plaintext != nil {
		clear(plaintext)
	}
	if err != nil {
		return Channel{}, err
	}
	hash, err := mutationHash("channel.credential.rotate", map[string]any{"channel_id": id, "expected_credential_version": expectedCredentialVersion, "credential_fingerprint": metadata.SecretFingerprint})
	if err != nil {
		return Channel{}, err
	}
	return s.repo.ApplyChannelMutation(ctx, ChannelMutation{Kind: "credential", Channel: Channel{ID: id}, Envelope: &envelope, Credential: &metadata, ExpectedCredentialVersion: expectedCredentialVersion, Actor: actor, Reason: strings.TrimSpace(reason), IdempotencyKey: strings.TrimSpace(idempotencyKey), RequestHash: hash, At: s.now()})
}

func (s *Service) AdoptLegacy(ctx context.Context, actor Actor, id string, expectedVersion uint64, input LegacyAdoption, reason, idempotencyKey string) (Channel, error) {
	if err := validateWrite(actor, reason, idempotencyKey); err != nil {
		return Channel{}, err
	}
	if !validID(id) || !validID(input.MappingID) || expectedVersion == 0 || input.ExpectedMappingVersion == 0 || input.RemoteChannelID == 0 {
		return Channel{}, ErrValidation
	}
	hash, err := mutationHash("channel.adopt", map[string]any{"channel_id": id, "expected_version": expectedVersion, "adoption": input})
	if err != nil {
		return Channel{}, err
	}
	return s.repo.ApplyChannelMutation(ctx, ChannelMutation{Kind: "adopt", Channel: Channel{ID: id}, ExpectedVersion: expectedVersion, Adoption: &input, AdoptionKeyring: s.keyring, Actor: actor, Reason: strings.TrimSpace(reason), IdempotencyKey: strings.TrimSpace(idempotencyKey), RequestHash: hash, At: s.now()})
}

func (s *Service) TestConnection(ctx context.Context, id string) (ConnectionResult, error) {
	if !validID(id) {
		return ConnectionResult{}, ErrValidation
	}
	channel, err := s.repo.GetChannel(ctx, id)
	if err != nil {
		return ConnectionResult{}, err
	}
	if channel.AdapterType != "openai-compatible" {
		return ConnectionResult{}, ErrModelDiscoveryUnavailable
	}
	envelope, _, err := s.repo.GetCredentialEnvelope(ctx, id)
	if err != nil {
		return ConnectionResult{}, err
	}
	plaintext, err := s.keyring.Open(secretbox.Sealed{KEKVersion: envelope.KEKVersion, Nonce: envelope.Nonce, Ciphertext: envelope.Ciphertext}, CredentialAAD(id))
	if err != nil {
		return ConnectionResult{}, ErrCredentialMissing
	}
	defer clear(plaintext)
	return s.tester.Test(ctx, channel.BaseURL, string(plaintext))
}

// ValidateUpstreamModelConfiguration permits explicit model IDs without requiring provider discovery.
func (s *Service) ValidateUpstreamModelConfiguration(ctx context.Context, id, upstreamModel string) (string, error) {
	upstreamModel = strings.TrimSpace(upstreamModel)
	if !validID(id) || upstreamModel == "" || len(upstreamModel) > 150 || strings.ContainsAny(upstreamModel, ",") || strings.ContainsFunc(upstreamModel, unicode.IsControl) {
		return "", ErrValidation
	}
	channel, err := s.repo.GetChannel(ctx, id)
	if err != nil {
		return "", err
	}
	if channel.Status != "active" || channel.AdapterType != "openai-compatible" {
		return "", ErrValidation
	}
	if _, err := s.normalizeInput(ChannelInput{Name: channel.Name, Provider: channel.Provider, AdapterType: channel.AdapterType, BaseURL: channel.BaseURL, Region: channel.Region, Settings: channel.Settings, DefaultPriority: channel.DefaultPriority, DefaultWeight: channel.DefaultWeight, Status: channel.Status}); err != nil {
		return "", err
	}
	envelope, _, err := s.repo.GetCredentialEnvelope(ctx, id)
	if err != nil {
		return "", err
	}
	plaintext, err := s.keyring.Open(secretbox.Sealed{KEKVersion: envelope.KEKVersion, Nonce: envelope.Nonce, Ciphertext: envelope.Ciphertext}, CredentialAAD(id))
	if err != nil {
		return "", ErrCredentialMissing
	}
	defer clear(plaintext)
	if len(strings.TrimSpace(string(plaintext))) == 0 || len(plaintext) > maxSecretLength {
		return "", ErrCredentialMissing
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	// Client validates DNS/IP policy; constructing it performs no HTTP request or dial.
	client, _, err := s.tester.Policy.Client(ctx, channel.BaseURL, 3*time.Second)
	if err != nil {
		return "", err
	}
	client.CloseIdleConnections()
	return channel.Name, nil
}

func (s *Service) VerifyUpstreamModel(ctx context.Context, id, upstreamModel string) (string, error) {
	if !validID(id) || strings.TrimSpace(upstreamModel) == "" {
		return "", ErrValidation
	}
	models, err := s.ListUpstreamModels(ctx, id)
	if err != nil {
		return "", err
	}
	for _, model := range models {
		if model == strings.TrimSpace(upstreamModel) {
			channel, err := s.repo.GetChannel(ctx, id)
			return channel.Name, err
		}
	}
	return "", ErrUpstreamModelMissing
}

func (s *Service) ListUpstreamModels(ctx context.Context, id string) ([]string, error) {
	if !validID(id) {
		return nil, ErrValidation
	}
	channel, err := s.repo.GetChannel(ctx, id)
	if err != nil {
		return nil, err
	}
	if channel.Status != "active" {
		return nil, ErrValidation
	}
	if channel.AdapterType != "openai-compatible" {
		return nil, ErrModelDiscoveryUnavailable
	}
	envelope, _, err := s.repo.GetCredentialEnvelope(ctx, id)
	if err != nil {
		return nil, err
	}
	plaintext, err := s.keyring.Open(secretbox.Sealed{KEKVersion: envelope.KEKVersion, Nonce: envelope.Nonce, Ciphertext: envelope.Ciphertext}, CredentialAAD(id))
	if err != nil {
		return nil, ErrCredentialMissing
	}
	defer clear(plaintext)
	return s.tester.ListModels(ctx, channel.BaseURL, string(plaintext))
}

func (s *Service) ListMappings(ctx context.Context, channelID string) ([]MappingView, error) {
	if !validID(channelID) {
		return nil, ErrValidation
	}
	return s.repo.ListChannelMappings(ctx, channelID)
}

func (s *Service) CreateMapping(ctx context.Context, actor Actor, channelID string, input MappingInput, reason, idempotencyKey string) (MappingView, error) {
	return s.applyMapping(ctx, actor, channelID, "", 0, input, reason, idempotencyKey, true)
}

func (s *Service) UpdateMapping(ctx context.Context, actor Actor, channelID, mappingID string, expectedVersion uint64, input MappingInput, reason, idempotencyKey string) (MappingView, error) {
	return s.applyMapping(ctx, actor, channelID, mappingID, expectedVersion, input, reason, idempotencyKey, false)
}

func (s *Service) applyMapping(ctx context.Context, actor Actor, channelID, mappingID string, expectedVersion uint64, input MappingInput, reason, idempotencyKey string, create bool) (MappingView, error) {
	if err := validateWrite(actor, reason, idempotencyKey); err != nil {
		return MappingView{}, err
	}
	if !validID(channelID) || (!create && (!validID(mappingID) || expectedVersion == 0)) {
		return MappingView{}, ErrValidation
	}
	channel, err := s.repo.GetChannel(ctx, channelID)
	if err != nil {
		return MappingView{}, err
	}
	ratio, err := billing.ParseRatio(strings.TrimSpace(input.CostRatio))
	if err != nil || ratio <= 0 {
		return MappingView{}, ErrValidation
	}
	evidence := input.VerificationEvidence
	if len(evidence) == 0 {
		evidence = json.RawMessage(`{}`)
	}
	if !validJSONObject(evidence) {
		return MappingView{}, ErrValidation
	}
	status := billing.MappingStatus(strings.TrimSpace(input.Status))
	if status == "" {
		status = billing.MappingActive
	}
	mapping := billing.ChannelMapping{ID: mappingID, ChannelID: channelID, Model: strings.TrimSpace(input.Model), ChannelName: channel.Name, UpstreamModel: strings.TrimSpace(input.UpstreamModel), Priority: input.Priority, Weight: input.Weight, CostRatio: ratio, Status: status, VerificationEvidence: evidence, DesiredVersion: expectedVersion}
	if create {
		id, idErr := billing.NewID()
		if idErr != nil {
			return MappingView{}, idErr
		}
		mapping.ID = id
	}
	if err := mapping.Validate(); err != nil {
		return MappingView{}, ErrValidation
	}
	operation := "channel.mapping.update"
	if create {
		operation = "channel.mapping.create"
	}
	hashValue := map[string]any{"mapping": mapping, "expected_version": expectedVersion}
	if create {
		hashValue = map[string]any{"channel_id": channelID, "input": input}
	} else if input.ExpectedPricingRevision != 0 {
		hashValue["expected_pricing_revision"] = input.ExpectedPricingRevision
	}
	if !create && input.RequireConsistentRouting {
		hashValue["require_consistent_routing"] = true
	}
	if !create && input.RequireOnboardingEvidence {
		hashValue["require_onboarding_evidence"] = true
	}
	hash, err := mutationHash(operation, hashValue)
	if err != nil {
		return MappingView{}, err
	}
	return s.repo.ApplyMappingMutation(ctx, MappingMutation{Create: create, Mapping: mapping, ExpectedVersion: expectedVersion, ExpectedPricingRevision: input.ExpectedPricingRevision, RequireConsistentRouting: input.RequireConsistentRouting, RequireOnboardingEvidence: input.RequireOnboardingEvidence, Actor: actor, Reason: strings.TrimSpace(reason), IdempotencyKey: strings.TrimSpace(idempotencyKey), RequestHash: hash, At: s.now()})
}

func (s *Service) normalizeInput(input ChannelInput) (ChannelInput, error) {
	input.Name, input.Provider, input.AdapterType, input.Region, input.Status = strings.TrimSpace(input.Name), strings.ToLower(strings.TrimSpace(input.Provider)), strings.ToLower(strings.TrimSpace(input.AdapterType)), strings.TrimSpace(input.Region), strings.TrimSpace(input.Status)
	if input.Status == "" {
		input.Status = "active"
	}
	if input.DefaultPriority < 0 || input.DefaultWeight < 1 || len(input.Name) == 0 || len(input.Name) > 100 || len(input.Provider) == 0 || len(input.Provider) > 50 || len(input.AdapterType) == 0 || len(input.AdapterType) > 50 || len(input.Region) > 100 || !validSlug(input.Provider) || input.AdapterType != "openai-compatible" || (input.Status != "active" && input.Status != "disabled") {
		return ChannelInput{}, ErrValidation
	}
	if len(input.Settings) == 0 {
		input.Settings = json.RawMessage(`{}`)
	}
	if !validJSONObject(input.Settings) {
		return ChannelInput{}, ErrValidation
	}
	var settings map[string]any
	if json.Unmarshal(input.Settings, &settings) != nil {
		return ChannelInput{}, ErrValidation
	}
	if rawGroup, ok := settings["group"]; ok {
		group, valid := rawGroup.(string)
		if !valid || len(strings.TrimSpace(group)) == 0 || len(strings.TrimSpace(group)) > 64 {
			return ChannelInput{}, ErrValidation
		}
	}
	normalizedURL, err := s.tester.Policy.ValidateTarget(input.BaseURL)
	if err != nil {
		return ChannelInput{}, err
	}
	input.BaseURL = normalizedURL
	return input, nil
}

func (s *Service) sealCredential(channelID, credential, actorID string, version uint64) ([]byte, SecretEnvelope, CredentialMetadata, error) {
	plaintext := []byte(strings.TrimSpace(credential))
	if len(plaintext) == 0 || len(plaintext) > maxSecretLength {
		clear(plaintext)
		return nil, SecretEnvelope{}, CredentialMetadata{}, ErrValidation
	}
	sum := sha256.Sum256(plaintext)
	sealed, err := s.keyring.Seal(plaintext, CredentialAAD(channelID))
	if err != nil {
		clear(plaintext)
		return nil, SecretEnvelope{}, CredentialMetadata{}, err
	}
	actor := actorID
	metadata := CredentialMetadata{ChannelID: channelID, SecretKEKVersion: sealed.KEKVersion, SecretFingerprint: hex.EncodeToString(sum[:]), Version: version, UpdatedBy: &actor}
	return plaintext, SecretEnvelope{KEKVersion: sealed.KEKVersion, Nonce: sealed.Nonce, Ciphertext: sealed.Ciphertext}, metadata, nil
}

func validateWrite(actor Actor, reason, idempotencyKey string) error {
	if actor.Role != "admin" || actor.Assurance != "step_up" || !validID(actor.UserID) {
		return ErrForbidden
	}
	reason, idempotencyKey = strings.TrimSpace(reason), strings.TrimSpace(idempotencyKey)
	if len(reason) < 2 || len(reason) > 500 || len(idempotencyKey) < 8 || len(idempotencyKey) > 128 {
		return ErrValidation
	}
	return nil
}

func (s *Service) ConfirmImage(ctx context.Context, actor Actor, mappingID string, input ImageConfirmation, key string) (MappingView, error) {
	input.Reason, key = strings.TrimSpace(input.Reason), strings.TrimSpace(key)
	if err := validateWrite(actor, input.Reason, key); err != nil {
		return MappingView{}, err
	}
	price, err := billing.ParsePrice(input.ProcurementPrice, billing.MaxUnitPrice)
	if err != nil || !validID(mappingID) || !validID(input.ChannelID) || input.Model == "" || strings.TrimSpace(input.Model) != input.Model ||
		len(input.Model) > 100 || input.ExpectedVersion == 0 || input.ExpectedPricingRevision == 0 || input.ExpectedChannelVersion == 0 ||
		input.ExpectedCredentialVersion == 0 || input.EffectiveFrom.IsZero() || !input.AllAllowedSizesConfirmed {
		return MappingView{}, ErrValidation
	}
	input.ProcurementPrice = price.String()
	input.EffectiveFrom = input.EffectiveFrom.UTC()
	for _, source := range []*string{&input.PriceSource, &input.RulesSource, &input.CapabilitySource, &input.ContractVersion} {
		*source = strings.TrimSpace(*source)
		if *source == "" || len(*source) > 500 || strings.ContainsAny(*source, "\r\n") {
			return MappingView{}, ErrValidation
		}
	}
	if len(input.ContractVersion) > 100 {
		return MappingView{}, ErrValidation
	}
	repository, ok := s.repo.(interface {
		ConfirmImageCandidate(context.Context, Actor, string, ImageConfirmation, string, string, time.Time) (MappingView, error)
	})
	if !ok {
		return MappingView{}, billing.ErrPublicationUnavailable
	}
	hash, err := mutationHash("channel.mapping.confirm_image", struct {
		MappingID string
		ImageConfirmation
	}{mappingID, input})
	if err != nil {
		return MappingView{}, err
	}
	return repository.ConfirmImageCandidate(ctx, actor, mappingID, input, key, hash, s.now())
}

func mutationHash(operation string, value any) (string, error) {
	payload, err := json.Marshal(struct {
		Operation string `json:"operation"`
		Value     any    `json:"value"`
	}{operation, value})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:]), nil
}

// CredentialAAD 将密文绑定到唯一渠道，避免跨渠道替换信封。
func CredentialAAD(channelID string) []byte { return []byte("una:channel-credential:" + channelID) }

func validID(value string) bool {
	value = strings.TrimSpace(value)
	if len(value) != 32 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func validSlug(value string) bool {
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			continue
		}
		return false
	}
	return value != ""
}

func validJSONObject(value json.RawMessage) bool {
	if !json.Valid(value) {
		return false
	}
	var object map[string]any
	return json.Unmarshal(value, &object) == nil && object != nil
}
