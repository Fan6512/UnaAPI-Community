package mysqlrepo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
)

func legacyCommand() newapi.ApplyChannelCommand {
	return newapi.ApplyChannelCommand{MappingID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Model: "model-a", DesiredVersion: 1, ChannelDesiredVersion: 1, ChannelName: "legacy", Provider: "cmcc", AdapterType: "openai-compatible", BaseURL: "https://api.example.com", Settings: json.RawMessage(`{"group":"default"}`), Credential: "synthetic-only", UpstreamModel: "upstream-a", Priority: 10, Weight: 2, CostRatio: "1.0000", Enabled: true}
}

func TestLegacyRemoteProof(t *testing.T) {
	for _, scenario := range []string{"valid-created", "valid-updated", "foreign-id", "extra-mirror", "missing-mirror", "version-conflict", "fingerprint-conflict", "credential-drift", "metadata-drift", "metadata-extra", "tag-drift", "route-drift", "extra-ability", "ability-drift", "remote-query-failure", "non-transactional-source"} {
		t.Run(scenario, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			mock.ExpectBegin()
			tx, err := db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			engine := "InnoDB"
			if scenario == "non-transactional-source" {
				engine = "MyISAM"
			}
			mock.ExpectQuery("SELECT TABLE_NAME,ENGINE").WithArgs("new_api").WillReturnRows(sqlmock.NewRows([]string{"TABLE_NAME", "ENGINE"}).AddRow("channels", engine).AddRow("una_channel_mirrors", "InnoDB").AddRow("abilities", "InnoDB"))
			c := legacyCommand()
			sum := sha256.Sum256([]byte(c.Credential))
			keyHash := hex.EncodeToString(sum[:])
			fingerprint, _ := newapi.ChannelFingerprint(c)
			if scenario == "valid-updated" {
				remote := uint64(99)
				c.ChannelID = &remote
				fingerprint, _ = newapi.ChannelFingerprint(c)
			}
			if scenario == "fingerprint-conflict" {
				fingerprint = "unproven"
			}
			if scenario != "non-transactional-source" {
				q := mock.ExpectQuery("SELECT mapping_id,channel_id,model,channel_name").WithArgs(uint64(99), c.MappingID)
				if scenario == "remote-query-failure" {
					q.WillReturnError(errors.New("synthetic-private-error"))
				} else {
					id, version := 99, 1
					if scenario == "foreign-id" {
						id = 100
					}
					if scenario == "version-conflict" {
						version = 2
					}
					rows := sqlmock.NewRows([]string{"mapping_id", "channel_id", "model", "channel_name", "upstream_model", "priority", "weight", "enabled", "desired_version", "request_fingerprint"})
					if scenario != "missing-mirror" {
						rows.AddRow(c.MappingID, id, c.Model, c.ChannelName, c.UpstreamModel, c.Priority, c.Weight, c.Enabled, version, fingerprint)
					}
					if scenario == "extra-mirror" {
						rows.AddRow("foreign", 99, c.Model, c.ChannelName, c.UpstreamModel, 10, 2, true, 1, fingerprint)
					}
					q.WillReturnRows(rows)
				}
			}
			stop := map[string]bool{"non-transactional-source": true, "foreign-id": true, "version-conflict": true, "extra-mirror": true, "missing-mirror": true, "remote-query-failure": true, "fingerprint-conflict": true}
			if !stop[scenario] {
				meta := `{"provider":"cmcc","adapter_type":"openai-compatible","desired_version":1,"settings":{"group":"default"}}`
				if scenario == "metadata-drift" {
					meta = `{}`
				}
				if scenario == "metadata-extra" {
					meta = `{"provider":"cmcc","adapter_type":"openai-compatible","desired_version":1,"settings":{"group":"default"},"private_extension":"must-not-be-overwritten"}`
				}
				actualHash := keyHash
				if scenario == "credential-drift" {
					actualHash = "foreign"
				}
				models := c.Model
				if scenario == "route-drift" {
					models += "extra-model"
				}
				mock.ExpectQuery("SELECT type,name,base_url,SHA2").WithArgs(uint64(99)).WillReturnRows(sqlmock.NewRows([]string{"type", "name", "base_url", "key_hash", "status", "weight", "priority", "group", "models", "model_mapping", "other_info", "tag"}).AddRow(1, c.ChannelName, c.BaseURL, actualHash, 1, 2, 10, "default", models, `{"model-a":"upstream-a"}`, meta, ""))
				if scenario != "metadata-drift" && scenario != "metadata-extra" && scenario != "credential-drift" && scenario != "route-drift" {
					model := c.Model
					if scenario == "ability-drift" {
						model = "foreign"
					}
					tag := ""
					if scenario == "tag-drift" {
						tag = "foreign-route"
					}
					rows := sqlmock.NewRows([]string{"group", "model", "enabled", "priority", "weight", "tag"}).AddRow("default", model, true, 10, 2, tag)
					if scenario == "extra-ability" {
						rows.AddRow("other", c.Model, true, 10, 2, "")
					}
					mock.ExpectQuery("SELECT .*abilities WHERE channel_id=.*FOR SHARE").WithArgs(uint64(99)).WillReturnRows(rows)
				}
			}
			var proof legacyRemoteProof
			err = verifyLegacyRemote(context.Background(), tx, "new_api", 99, c, keyHash, &proof)
			if scenario == "valid-created" || scenario == "valid-updated" {
				if err != nil {
					t.Fatal(err)
				}
				if proof.RequestFingerprint != fingerprint || !proof.CredentialMatch || !proof.RoutingMatch {
					t.Fatal("verified remote proof not retained")
				}
			} else if !errors.Is(err, channeladmin.ErrAdoptionBlocked) {
				t.Fatalf("unproven identity accepted: %v", err)
			}
			if err = mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLegacySourceOptIn(t *testing.T) {
	r := New(nil)
	if r.legacyChannelSchema != "" {
		t.Fatal("adoption must be off by default")
	}
	for _, bad := range []string{"a.b", "`new_api`", "new_api;DROP TABLE channels", "../new_api"} {
		if r.ConfigureLegacyChannelSource(bad) == nil {
			t.Fatal("unsafe schema accepted")
		}
	}
	if r.ConfigureLegacyChannelSource("new_api") != nil {
		t.Fatal("valid schema rejected")
	}
}
