package mysqlrepo

import (
	"context"
	"fmt"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

const modelAvailabilitySQL = `SELECT p.model,p.serving,
CASE WHEN p.pricing_unit='per_token' THEN p.input_price IS NOT NULL AND p.output_price IS NOT NULL
WHEN p.pricing_unit IN ('per_image','per_second','per_request') THEN p.unit_price IS NOT NULL ELSE FALSE END,
EXISTS(SELECT 1 FROM channel_mappings m JOIN upstream_channels c ON c.id=m.channel_id
WHERE m.model=p.model AND m.status='active' AND c.status='active'
AND m.newapi_channel_id IS NOT NULL AND m.newapi_channel_id>0
AND m.synced_version=m.desired_version AND c.synced_version=c.desired_version)
FROM model_pricing p WHERE p.status='active' AND p.v1_status='enabled' ORDER BY p.model`

func (r *Repository) ListModelAvailability(ctx context.Context) ([]billing.ModelAvailability, error) {
	rows, err := r.db.QueryContext(ctx, modelAvailabilitySQL)
	if err != nil {
		return nil, fmt.Errorf("list model availability: %w", err)
	}
	defer rows.Close()
	items := make([]billing.ModelAvailability, 0)
	for rows.Next() {
		var item billing.ModelAvailability
		if err := rows.Scan(&item.Model, &item.Serving, &item.HasPricing, &item.HasSyncedChannel); err != nil {
			return nil, fmt.Errorf("scan model availability: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate model availability: %w", err)
	}
	return items, nil
}
