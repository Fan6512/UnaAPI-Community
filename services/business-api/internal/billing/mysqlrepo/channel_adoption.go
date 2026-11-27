package mysqlrepo

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"regexp"
	"strings"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/channelmirror"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
)

var legacySchemaName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,63}$`)

type legacyRemoteProof struct {
	RequestFingerprint string `json:"request_fingerprint"`
	OriginalIDShape    string `json:"original_id_shape"`
	ChannelVersion     uint64 `json:"channel_version"`
	MappingVersion     uint64 `json:"mapping_version"`
	CredentialMatch    bool   `json:"credential_match"`
	RoutingMatch       bool   `json:"routing_match"`
}

// ConfigureLegacyChannelSource opts into same-server, read-only NewAPI proof.
// Configure once at startup; no default or request-supplied schema is accepted.
func (r *Repository) ConfigureLegacyChannelSource(schema string) error {
	if schema != "" && !legacySchemaName.MatchString(schema) {
		return channeladmin.ErrValidation
	}
	r.legacyChannelSchema = schema
	return nil
}

func (r *Repository) adoptLegacyChannelTx(ctx context.Context, tx *sql.Tx, mutation channeladmin.ChannelMutation, proof *legacyRemoteProof) (channeladmin.Channel, error) {
	blocked := channeladmin.ErrAdoptionBlocked
	a := mutation.Adoption
	if r.legacyChannelSchema == "" || a == nil || mutation.AdoptionKeyring.CurrentVersion() == "" {
		return channeladmin.Channel{}, blocked
	}
	// Match normal mirror preparation: Model -> Channel -> Mapping -> State.
	observed, err := mappingByIDTx(ctx, tx, a.MappingID, false)
	if err != nil {
		return channeladmin.Channel{}, err
	}
	var model string
	if err = tx.QueryRowContext(ctx, `SELECT model FROM model_pricing WHERE model=? FOR SHARE`, observed.Model).Scan(&model); err != nil {
		return channeladmin.Channel{}, err
	}
	c, err := channelByIDTx(ctx, tx, mutation.Channel.ID, true)
	if err != nil {
		return c, err
	}
	m, err := mappingByIDTx(ctx, tx, a.MappingID, true)
	if err != nil {
		return c, err
	}
	if c.DesiredVersion != mutation.ExpectedVersion || m.DesiredVersion != a.ExpectedMappingVersion {
		return c, channeladmin.ErrVersionConflict
	}
	if c.MappingCount != 1 || m.ChannelID != c.ID || m.Model != observed.Model || c.SyncedVersion == nil || *c.SyncedVersion != c.DesiredVersion || m.SyncedVersion == nil || *m.SyncedVersion != m.DesiredVersion || m.NewAPIChannelID == nil || *m.NewAPIChannelID != a.RemoteChannelID || c.Credential == nil {
		return c, blocked
	}
	var classification string
	var remote sql.NullInt64
	var pending, bootstrap sql.NullString
	if err = tx.QueryRowContext(ctx, `SELECT classification,remote_channel_id,inflight_operation_id,bootstrap_operation_id FROM channel_mirror_state WHERE channel_id=? FOR UPDATE`, c.ID).Scan(&classification, &remote, &pending, &bootstrap); err != nil {
		return c, blocked
	}
	if classification != "legacy_blocked" || remote.Valid || pending.Valid || bootstrap.Valid {
		return c, blocked
	}
	var count int
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`SELECT COUNT(*) FROM channel_mirror_operations WHERE channel_id=? OR mapping_id=?`, []any{c.ID, m.ID}},
		{`SELECT COUNT(*) FROM channel_mappings WHERE newapi_channel_id=? AND (channel_id IS NULL OR channel_id<>?)`, []any{a.RemoteChannelID, c.ID}},
		{`SELECT COUNT(*) FROM channel_mirror_state WHERE remote_channel_id=?`, []any{a.RemoteChannelID}},
	} {
		if err = tx.QueryRowContext(ctx, q.sql, q.args...).Scan(&count); err != nil {
			return c, err
		}
		if count != 0 {
			return c, blocked
		}
	}
	p, err := mirrorProjectionTx(ctx, tx, m.ID)
	if err != nil {
		return c, err
	}
	command, err := channelmirror.BuildCommand(p, mutation.AdoptionKeyring)
	if err != nil {
		return c, err
	}
	defer func() { command.Credential = "" }()
	if err = verifyLegacyRemote(ctx, tx, r.legacyChannelSchema, a.RemoteChannelID, command, c.Credential.SecretFingerprint, proof); err != nil {
		return c, err
	}
	// New intent, never a fabricated confirmation or a replay of old dead-letter.
	res, err := tx.ExecContext(ctx, `UPDATE channel_mirror_state SET classification='ready',remote_channel_id=? WHERE channel_id=? AND classification='legacy_blocked' AND remote_channel_id IS NULL AND inflight_operation_id IS NULL AND bootstrap_operation_id IS NULL`, a.RemoteChannelID, c.ID)
	if err != nil {
		return c, err
	}
	if n, e := res.RowsAffected(); e != nil || n != 1 {
		return c, blocked
	}
	if _, err = tx.ExecContext(ctx, `UPDATE upstream_channels SET desired_version=desired_version+1,updated_at=? WHERE id=?`, mutation.At, c.ID); err != nil {
		return c, err
	}
	if err = enqueueBumpedMappings(ctx, tx, c.ID, c.Name, []mappingVersion{{id: m.ID, version: m.DesiredVersion}}, mutation.At); err != nil {
		return c, err
	}
	return c, nil
}

func sameJSONObject(a, b []byte) bool {
	var left, right map[string]any
	return json.Unmarshal(a, &left) == nil && json.Unmarshal(b, &right) == nil && left != nil && right != nil && reflect.DeepEqual(left, right)
}

func verifyLegacyRemote(ctx context.Context, tx *sql.Tx, schema string, remoteID uint64, command newapi.ApplyChannelCommand, credentialFingerprint string, proof *legacyRemoteProof) error {
	blocked := channeladmin.ErrAdoptionBlocked
	credentialHash := sha256.Sum256([]byte(command.Credential))
	if !command.Enabled || hex.EncodeToString(credentialHash[:]) != credentialFingerprint {
		return blocked
	}
	// InnoDB row locks and MDL remain held until the local mutation commits.
	rows, err := tx.QueryContext(ctx, `SELECT TABLE_NAME,ENGINE FROM information_schema.TABLES WHERE TABLE_SCHEMA=? AND TABLE_NAME IN ('channels','una_channel_mirrors','abilities') AND TABLE_TYPE='BASE TABLE'`, schema)
	if err != nil {
		return blocked
	}
	engines := map[string]bool{}
	for rows.Next() {
		var name, engine string
		if rows.Scan(&name, &engine) != nil {
			rows.Close()
			return blocked
		}
		engines[name] = engine == "InnoDB"
	}
	err = rows.Err()
	rows.Close()
	if err != nil || !engines["channels"] || !engines["una_channel_mirrors"] || !engines["abilities"] {
		return blocked
	}
	prefix := "`" + schema + "`."
	// Lock mirror before channel, matching the fork writer's lock order.
	rows, err = tx.QueryContext(ctx, `SELECT mapping_id,channel_id,model,channel_name,upstream_model,priority,weight,enabled,desired_version,request_fingerprint FROM `+prefix+`una_channel_mirrors WHERE channel_id=? OR mapping_id=? ORDER BY mapping_id FOR SHARE`, remoteID, command.MappingID)
	if err != nil {
		return blocked
	}
	n := 0
	fingerprint := ""
	for rows.Next() {
		var mid, model, name, upstream, fp string
		var id, version uint64
		var priority, weight int64
		var enabled bool
		if rows.Scan(&mid, &id, &model, &name, &upstream, &priority, &weight, &enabled, &version, &fp) != nil {
			rows.Close()
			return blocked
		}
		n++
		if mid != command.MappingID || id != remoteID || model != command.Model || name != command.ChannelName || upstream != command.UpstreamModel || priority != command.Priority || weight != command.Weight || enabled != command.Enabled || version != command.DesiredVersion {
			rows.Close()
			return blocked
		}
		fingerprint = fp
	}
	err = rows.Err()
	rows.Close()
	if err != nil || n != 1 {
		return blocked
	}
	// Original v2 creation used null ID, later updates used the physical ID.
	command.ChannelID = nil
	created, e1 := newapi.ChannelFingerprint(command)
	command.ChannelID = &remoteID
	updated, e2 := newapi.ChannelFingerprint(command)
	if e1 != nil || e2 != nil || created == updated || (fingerprint != created && fingerprint != updated) {
		return blocked
	}
	var typ, status int
	var name, base, keyHash, group, models, tag string
	var weight, priority int64
	var mapping, metadata []byte
	err = tx.QueryRowContext(ctx, `SELECT type,name,base_url,SHA2(`+"`key`"+`,256),status,weight,priority,`+"`group`"+`,models,model_mapping,other_info,COALESCE(tag,'') FROM `+prefix+`channels WHERE id=? FOR SHARE`, remoteID).Scan(&typ, &name, &base, &keyHash, &status, &weight, &priority, &group, &models, &mapping, &metadata, &tag)
	if err != nil {
		return blocked
	}
	expectedStatus := 2
	if command.Enabled {
		expectedStatus = 1
	}
	var settings struct {
		Group string `json:"group"`
	}
	settings.Group = "default"
	if json.Unmarshal(command.Settings, &settings) != nil {
		return blocked
	}
	settings.Group = strings.TrimSpace(settings.Group)
	expectedMapping, _ := json.Marshal(map[string]string{command.Model: command.UpstreamModel})
	expectedMetadata, _ := json.Marshal(struct {
		Provider       string          `json:"provider"`
		AdapterType    string          `json:"adapter_type"`
		DesiredVersion uint64          `json:"desired_version"`
		Settings       json.RawMessage `json:"settings"`
	}{command.Provider, command.AdapterType, command.ChannelDesiredVersion, command.Settings})
	if typ != 1 || name != command.ChannelName || base != command.BaseURL || len(credentialFingerprint) != 64 || keyHash != credentialFingerprint || status != expectedStatus || weight != command.Weight || priority != command.Priority || group != settings.Group || models != command.Model || !sameJSONObject(mapping, expectedMapping) || !sameJSONObject(metadata, expectedMetadata) {
		return blocked
	}
	rows, err = tx.QueryContext(ctx, `SELECT `+"`group`"+`,model,enabled,priority,weight,COALESCE(tag,'') FROM `+prefix+`abilities WHERE channel_id=? FOR SHARE`, remoteID)
	if err != nil {
		return blocked
	}
	n = 0
	for rows.Next() {
		var g, m, abilityTag string
		var enabled bool
		var p, w int64
		if rows.Scan(&g, &m, &enabled, &p, &w, &abilityTag) != nil {
			rows.Close()
			return blocked
		}
		n++
		if g != group || m != command.Model || enabled != command.Enabled || p != command.Priority || w != command.Weight || abilityTag != tag {
			rows.Close()
			return blocked
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil || n != 1 {
		return blocked
	}
	if proof != nil {
		shape := "null"
		if fingerprint == updated {
			shape = "remote_id"
		}
		*proof = legacyRemoteProof{RequestFingerprint: fingerprint, OriginalIDShape: shape, ChannelVersion: command.ChannelDesiredVersion, MappingVersion: command.DesiredVersion, CredentialMatch: true, RoutingMatch: true}
	}
	return nil
}
