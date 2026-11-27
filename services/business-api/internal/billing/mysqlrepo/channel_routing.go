package mysqlrepo

import (
	"context"
	"database/sql"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

// The caller holds the channel row lock; all mappings share native channel routing.
func requireConsistentChannelRoutingTx(ctx context.Context, tx *sql.Tx, channelID, excludedID string, priority, weight int64) error {
	if channelID == "" {
		return billing.ErrOnboardingRoutingConflict
	}
	var conflicts int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM channel_mappings WHERE channel_id=? AND id<>? AND (priority<>? OR weight<>?)`, channelID, excludedID, priority, weight).Scan(&conflicts); err != nil {
		return err
	}
	if conflicts != 0 {
		return billing.ErrOnboardingRoutingConflict
	}
	return nil
}
