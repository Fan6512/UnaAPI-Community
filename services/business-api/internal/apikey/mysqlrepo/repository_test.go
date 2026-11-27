package mysqlrepo

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey"
)

func apiKeyRows(at time.Time) *sqlmock.Rows {
	return sqlmock.NewRows(strings.Split(columns, ",")).AddRow("key-1", "user-a", "default", "operation-1", "sk-una-abc", "12345678", "bcrypt", "lookup", "v1", "42", "default", "active", "consumed", nil, at, nil, nil, nil, nil, at, at)
}

func asyncAPIKeyRows(key apikey.APIKey) *sqlmock.Rows {
	return sqlmock.NewRows(strings.Split(columns, ",")).AddRow(
		key.ID, key.UserID, key.Name, key.ProvisionOperationID,
		nil, nil, nil, nil, nil, nil, nil,
		key.Status, key.DeliveryStatus, key.DeliveryExpiresAt, key.DeliveryConsumedAt,
		nil, nil, key.LastUsedAt, key.RevokedAt, key.CreatedAt, key.UpdatedAt,
	)
}

func TestListPutsOwnershipInSQL(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := New(db)
	at := time.Now().UTC()
	listSQL := "SELECT " + columns + " FROM api_keys WHERE user_id=? ORDER BY created_at DESC,id DESC"
	mock.ExpectQuery(regexp.QuoteMeta(listSQL)).WithArgs("user-a").WillReturnRows(apiKeyRows(at))
	keys, err := repo.ListByUser(context.Background(), "user-a")
	if err != nil || len(keys) != 1 {
		t.Fatalf("list failed: %v %+v", err, keys)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
