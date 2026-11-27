package mysqlrepo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
)

func legacyWriteChannelRows() *sqlmock.Rows {
	cols := make([]string, 15)
	for i := range cols {
		cols[i] = fmt.Sprint(i)
	}
	now := time.Now()
	return sqlmock.NewRows(cols).AddRow("channel", "legacy", "cmcc", "openai-compatible", "https://example.test", "", []byte(`{}`), 0, 1, "active", 1, 1, nil, now, now)
}

func legacyWriteMappingRows() *sqlmock.Rows {
	cols := strings.Split(mappingColumns, ",")
	now := time.Now()
	return sqlmock.NewRows(cols).AddRow("mapping", "channel", "model-a", "legacy", 99, "upstream-a", 0, 1, "1.0000", "active", 1, 1, nil, now, now)
}

func legacyTextPricingRows(model string) *sqlmock.Rows {
	now := time.Now()
	return sqlmock.NewRows(strings.Split(pricingColumns, ",")).AddRow("pricing", model, "示例模型", "una", "text", "per_token", "1.000000", "2.000000", nil, "1.0000", "0.400000", "0.800000", nil, nil, "enabled", "active", true, now, now, nil)
}

func TestLegacyOrdinaryWritesRollback(t *testing.T) {
	for _, kind := range []string{"update", "credential", "mapping-create", "mapping-update"} {
		t.Run(kind, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if kind == "update" || kind == "credential" {
				mock.ExpectQuery("SELECT DISTINCT model FROM channel_mappings WHERE channel_id").WithArgs("channel").WillReturnRows(sqlmock.NewRows([]string{"model"}).AddRow("model-a"))
			}
			mock.ExpectBegin()
			if kind == "update" || kind == "credential" {
				mock.ExpectQuery("SELECT model FROM model_pricing WHERE model=.*FOR UPDATE").WithArgs("model-a").WillReturnRows(sqlmock.NewRows([]string{"model"}).AddRow("model-a"))
				mock.ExpectQuery("SELECT active_price_operation_id FROM model_pricing WHERE model=").WithArgs("model-a").WillReturnRows(sqlmock.NewRows([]string{"active_price_operation_id"}).AddRow(nil))
			}
			mock.ExpectExec("INSERT INTO admin_command_receipts").WillReturnResult(sqlmock.NewResult(1, 1))
			isMapping := strings.HasPrefix(kind, "mapping-")
			if isMapping {
				if kind == "mapping-update" {
					mock.ExpectQuery("SELECT model FROM channel_mappings WHERE id").WithArgs("mapping").WillReturnRows(sqlmock.NewRows([]string{"model"}).AddRow("model-a"))
				}
				mock.ExpectQuery("SELECT model,revision FROM model_pricing .*FOR SHARE").WithArgs("model-a", "model-a").WillReturnRows(sqlmock.NewRows([]string{"model", "revision"}).AddRow("model-a", 1))
				mock.ExpectQuery("SELECT active_price_operation_id FROM model_pricing WHERE model=").WithArgs("model-a").WillReturnRows(sqlmock.NewRows([]string{"active_price_operation_id"}).AddRow(nil))
				if kind == "mapping-create" {
					mock.ExpectQuery("SELECT .* FROM model_pricing WHERE model=").WithArgs("model-a").WillReturnRows(legacyTextPricingRows("model-a"))
				}
				mock.ExpectQuery("SELECT name FROM upstream_channels .*FOR UPDATE").WithArgs("channel").WillReturnRows(sqlmock.NewRows([]string{"name"}).AddRow("legacy"))
				if kind == "mapping-update" {
					mock.ExpectQuery("SELECT .* FROM channel_mappings WHERE id=.*FOR UPDATE").WithArgs("mapping").WillReturnRows(legacyWriteMappingRows())
				}
			} else {
				mock.ExpectQuery("SELECT .* FROM upstream_channels WHERE id=.*FOR UPDATE").WithArgs("channel").WillReturnRows(legacyWriteChannelRows())
				mock.ExpectQuery("SELECT channel_id,secret_kek_version,secret_fingerprint,version,updated_by,created_at,updated_at FROM channel_credentials").WithArgs("channel").WillReturnRows(sqlmock.NewRows([]string{"channel_id", "kek", "fingerprint", "version", "updated_by", "created_at", "updated_at"}))
				mock.ExpectQuery("SELECT COUNT.*FROM channel_mappings WHERE channel_id").WithArgs("channel").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
				mock.ExpectQuery("SELECT DISTINCT model FROM channel_mappings WHERE channel_id").WithArgs("channel").WillReturnRows(sqlmock.NewRows([]string{"model"}).AddRow("model-a"))
				if kind == "credential" {
					mock.ExpectQuery("SELECT version FROM channel_credentials .*FOR UPDATE").WithArgs("channel").WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow(1))
				}
				mock.ExpectQuery("SELECT m.id,m.desired_version,NOT .* FROM channel_mappings m .*FOR UPDATE").WithArgs("channel").WillReturnRows(sqlmock.NewRows([]string{"id", "desired_version", "mirror"}).AddRow("mapping", 1, true))
			}
			mock.ExpectQuery("SELECT classification FROM channel_mirror_state .*FOR UPDATE").WithArgs("channel").WillReturnRows(sqlmock.NewRows([]string{"classification"}).AddRow("legacy_blocked"))
			// 除事务内 processing 回执外不允许任何写入；拒绝必须完整回滚。
			mock.ExpectRollback()
			r := New(db)
			if isMapping {
				_, err = r.ApplyMappingMutation(context.Background(), channeladmin.MappingMutation{Create: kind == "mapping-create", Mapping: billing.ChannelMapping{ID: "mapping", ChannelID: "channel", Model: "model-a"}, ExpectedVersion: 1})
			} else {
				_, err = r.ApplyChannelMutation(context.Background(), channeladmin.ChannelMutation{Kind: kind, Channel: channeladmin.Channel{ID: "channel"}, ExpectedVersion: 1, ExpectedCredentialVersion: 1, Envelope: &channeladmin.SecretEnvelope{}, Credential: &channeladmin.CredentialMetadata{}})
			}
			if !errors.Is(err, channeladmin.ErrLegacyReadOnly) {
				t.Fatalf("write not rejected with dedicated error: %v", err)
			}
			if err = mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestWritableChannelStateErrors(t *testing.T) {
	for _, state := range []string{"ready", "legacy_blocked", "unknown", "missing", "query-error"} {
		t.Run(state, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			mock.ExpectBegin()
			tx, _ := db.Begin()
			defer tx.Rollback()
			q := mock.ExpectQuery("SELECT classification FROM channel_mirror_state .*FOR UPDATE").WithArgs("channel")
			source := errors.New("synthetic database unavailable")
			switch state {
			case "missing":
				q.WillReturnError(sql.ErrNoRows)
			case "query-error":
				q.WillReturnError(source)
			default:
				q.WillReturnRows(sqlmock.NewRows([]string{"classification"}).AddRow(state))
			}
			err = requireWritableChannelTx(context.Background(), tx, "channel")
			switch state {
			case "ready":
				if err != nil {
					t.Fatal(err)
				}
			case "legacy_blocked":
				if !errors.Is(err, channeladmin.ErrLegacyReadOnly) {
					t.Fatal(err)
				}
			default:
				if err == nil || errors.Is(err, channeladmin.ErrLegacyReadOnly) {
					t.Fatalf("database/state error disguised: %v", err)
				}
			}
			if state == "missing" && !errors.Is(err, sql.ErrNoRows) {
				t.Fatal("lost missing-row cause")
			}
			if state == "query-error" && !errors.Is(err, source) {
				t.Fatal("lost database cause")
			}
			if err = mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
