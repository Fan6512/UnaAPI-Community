package mysqlrepo

import (
	"context"
	"database/sql"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

// Called after locking the recipient wallet. Daily reversal takes the same
// wallet lock before publishing a review, so conversion cannot race past it.
func checkReferralConversionRisk(ctx context.Context, tx *sql.Tx, userID string) error {
	var blocked bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM referral_risk_events r JOIN referral_daily_settlements s ON s.id=r.target_id WHERE r.target_type='daily_settlement' AND s.inviter_user_id=? AND r.status IN ('review_required','held','rejected'))`, userID).Scan(&blocked)
	if err != nil {
		return err
	}
	if blocked {
		return wallet.ErrRiskRestricted
	}
	return nil
}
