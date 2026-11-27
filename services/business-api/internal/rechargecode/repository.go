package rechargecode

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
)

const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var ErrUnavailable = errors.New("recharge code unavailable")

func Normalize(raw string) (string, error) {
	raw = strings.ToUpper(strings.TrimSpace(raw))
	raw = strings.NewReplacer("-", "", " ", "", "_", "").Replace(raw)
	if len(raw) == 15 && strings.HasPrefix(raw, "UNA") {
		raw = raw[3:]
	}
	if len(raw) != 12 {
		return "", ErrUnavailable
	}
	for _, c := range raw {
		if !strings.ContainsRune(alphabet, c) {
			return "", ErrUnavailable
		}
	}
	return raw, nil
}
func newCode() (string, error) {
	raw := make([]byte, 12)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	// 256 is divisible by 32: masking samples every alphabet character uniformly.
	for i := range raw {
		raw[i] = alphabet[raw[i]&31]
	}
	return string(raw), nil
}

type Code struct {
	ID        string    `json:"-"`
	UserID    string    `json:"-"`
	Code      string    `json:"code"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

func (c Code) Display() string { return "UNA-" + c.Code[:4] + "-" + c.Code[4:8] + "-" + c.Code[8:] }

type Repository struct{ db *sql.DB }

func New(db *sql.DB) *Repository { return &Repository{db: db} }
func (r *Repository) Current(ctx context.Context, userID string) (*Code, error) {
	var c Code
	err := r.db.QueryRowContext(ctx, `SELECT id,user_id,code,status,created_at FROM recharge_codes WHERE active_user_id=?`, userID).Scan(&c.ID, &c.UserID, &c.Code, &c.Status, &c.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// Lock the owner first, matching order creation; disable/rotate cannot race a new order insert.
func (r *Repository) Change(ctx context.Context, userID, action string) (*Code, error) {
	for attempt := 0; attempt < 3; attempt++ {
		code, err := newCode()
		if err != nil {
			return nil, err
		}
		var raw [16]byte
		if _, err = rand.Read(raw[:]); err != nil {
			return nil, err
		}
		tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
		if err != nil {
			return nil, err
		}
		var status string
		err = tx.QueryRowContext(ctx, `SELECT status FROM users WHERE id=? FOR UPDATE`, userID).Scan(&status)
		if err != nil || status != "active" {
			tx.Rollback()
			return nil, ErrUnavailable
		}
		if action == "create" {
			var existing Code
			err = tx.QueryRowContext(ctx, `SELECT id,user_id,code,status,created_at FROM recharge_codes WHERE active_user_id=?`, userID).Scan(&existing.ID, &existing.UserID, &existing.Code, &existing.Status, &existing.CreatedAt)
			if err == nil {
				tx.Rollback()
				return &existing, nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				tx.Rollback()
				return nil, err
			}
		} else if action != "disable" && action != "rotate" {
			tx.Rollback()
			return nil, ErrUnavailable
		}
		if action != "create" {
			_, err = tx.ExecContext(ctx, `UPDATE recharge_codes SET status='disabled',disabled_at=UTC_TIMESTAMP(6) WHERE active_user_id=?`, userID)
			if err != nil {
				tx.Rollback()
				return nil, err
			}
		}
		if action == "disable" {
			err = tx.Commit()
			return nil, err
		}
		c := Code{ID: hex.EncodeToString(raw[:]), UserID: userID, Code: code, Status: "active", CreatedAt: time.Now().UTC()}
		_, err = tx.ExecContext(ctx, `INSERT INTO recharge_codes(id,user_id,code,status,created_at) VALUES(?,?,?,'active',?)`, c.ID, c.UserID, c.Code, c.CreatedAt)
		if err != nil {
			tx.Rollback()
			var duplicate *mysql.MySQLError
			if errors.As(err, &duplicate) && duplicate.Number == 1062 {
				continue
			}
			return nil, err
		}
		if err = tx.Commit(); err != nil {
			return nil, err
		}
		return &c, nil
	}
	return nil, fmt.Errorf("generate unique recharge code")
}
func (r *Repository) Resolve(ctx context.Context, raw string) (Code, string, error) {
	code, err := Normalize(raw)
	if err != nil {
		return Code{}, "", err
	}
	var c Code
	var email string
	err = r.db.QueryRowContext(ctx, `SELECT c.id,c.user_id,c.code,c.status,c.created_at,u.email FROM recharge_codes c JOIN users u ON u.id=c.user_id WHERE c.code=? AND c.status='active' AND u.status='active'`, code).Scan(&c.ID, &c.UserID, &c.Code, &c.Status, &c.CreatedAt, &email)
	if errors.Is(err, sql.ErrNoRows) {
		return Code{}, "", ErrUnavailable
	}
	if err != nil {
		return Code{}, "", err
	}
	// Never expose email domain, user ID or payer identity to public visitors.
	prefix := "*"
	if at := strings.IndexByte(email, '@'); at > 0 {
		prefix = string([]rune(email[:at])[0])
	}
	return c, prefix + "***", nil
}

type Record struct {
	Amount     int64     `json:"amount"`
	CreditedAt time.Time `json:"credited_at"`
	Reference  string    `json:"reference"`
	Status     string    `json:"status"`
}

func (r *Repository) Records(ctx context.Context, userID string) ([]Record, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT amount,credited_at,RIGHT(order_no,4),status FROM payment_orders WHERE user_id=? AND business_type='recharge_code' AND status='credited' ORDER BY credited_at DESC,id DESC LIMIT 100`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Record, 0)
	for rows.Next() {
		var item Record
		if err = rows.Scan(&item.Amount, &item.CreditedAt, &item.Reference, &item.Status); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
