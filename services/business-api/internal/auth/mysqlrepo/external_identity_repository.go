package mysqlrepo

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth"
	mysqlDriver "github.com/go-sql-driver/mysql"
)

func (r *Repository) ByProviderSubject(ctx context.Context, provider, subject string) (string, error) {
	var userID string
	err := r.db.QueryRowContext(ctx, `SELECT user_id FROM external_identities WHERE provider=? AND subject=? LIMIT 1`, provider, subject).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", auth.ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("lookup external identity: %w", err)
	}
	return userID, nil
}

func (r *Repository) Bind(ctx context.Context, provider, subject, userID string, at time.Time) error {
	id, err := randomID()
	if err != nil {
		return err
	}
	_, err = r.db.ExecContext(ctx, `INSERT INTO external_identities(id,provider,subject,user_id,created_at) VALUES(?,?,?,?,?)`, id, provider, subject, userID, at)
	if err != nil {
		var me *mysqlDriver.MySQLError
		if errors.As(err, &me) && me.Number == 1062 {
			return auth.ErrIdentityConflict
		}
		return fmt.Errorf("bind external identity: %w", err)
	}
	return nil
}

func randomID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
