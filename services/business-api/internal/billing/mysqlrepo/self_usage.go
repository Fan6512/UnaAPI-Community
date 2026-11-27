package mysqlrepo

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

const selfUsageSelect = `SELECT u.id,u.model,u.created_at,u.prompt_tokens,u.completion_tokens,u.cached_prompt_tokens,u.cost,u.is_billed,u.charged_amount,u.status FROM (SELECT r.id,r.model,r.created_at,r.prompt_tokens,r.completion_tokens,r.cached_prompt_tokens,CAST(r.cost AS CHAR) AS cost,r.is_billed,CAST(-t.amount AS CHAR) AS charged_amount,r.status,r.user_id FROM request_logs r LEFT JOIN image_api_reservations iar ON iar.fork_request_id=JSON_UNQUOTE(JSON_EXTRACT(r.image_billing_snapshot,'$.request_id')) AND iar.token_id=r.newapi_token_id AND iar.user_id=r.user_id AND iar.api_key_id=r.api_key_id LEFT JOIN transactions t ON t.transaction_no=IF(iar.request_id IS NULL,CONCAT('bill:',r.newapi_log_id),CONCAT('image-resolve:',iar.request_id)) AND t.user_id=r.user_id AND t.related_log_id=r.id AND t.type='consume' WHERE r.user_id=? AND (iar.request_id IS NULL OR iar.state<>'charged') UNION ALL SELECT iar.request_id,iar.model,iar.created_at,NULL,NULL,NULL,CAST(CAST(COALESCE(CAST(JSON_UNQUOTE(JSON_EXTRACT(iar.fixed_image,'$.unit_price')) AS DECIMAL(16,0))/1000000,iar.sale_amount) AS DECIMAL(12,6)) AS CHAR),TRUE,CAST(-t.amount AS CHAR),COALESCE((SELECT r2.status FROM request_logs r2 WHERE JSON_UNQUOTE(JSON_EXTRACT(r2.image_billing_snapshot,'$.request_id'))=iar.fork_request_id AND r2.newapi_token_id=iar.token_id AND r2.user_id=iar.user_id AND r2.api_key_id=iar.api_key_id ORDER BY r2.created_at DESC,r2.id DESC LIMIT 1),IF(iar.result_json IS NULL,'failed','success')),iar.user_id FROM image_api_reservations iar LEFT JOIN transactions t ON t.transaction_no=CONCAT('image-resolve:',iar.request_id) AND t.user_id=iar.user_id AND t.type='consume' WHERE iar.user_id=? AND iar.state='charged') u`

// ListSelfUsage reads settled wallet amounts alongside exact six-place usage cost.
func (r *Repository) ListSelfUsage(ctx context.Context, userID string, limit int, cursor *billing.LogCursor) ([]billing.SelfUsage, error) {
	if strings.TrimSpace(userID) == "" || limit < 1 || limit > 101 {
		return nil, billing.ErrValidation
	}
	query := selfUsageSelect
	args := []any{userID, userID}
	if cursor != nil {
		query += " WHERE (u.created_at<? OR (u.created_at=? AND u.id<?))"
		args = append(args, cursor.CreatedAt, cursor.CreatedAt, cursor.ID)
	}
	query += " ORDER BY u.created_at DESC,u.id DESC LIMIT ?"
	args = append(args, limit)
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list self usage: %w", err)
	}
	defer rows.Close()
	items := make([]billing.SelfUsage, 0)
	for rows.Next() {
		var item billing.SelfUsage
		var charged sql.NullString
		if err := rows.Scan(&item.ID, &item.Model, &item.CreatedAt, &item.PromptTokens, &item.CompletionTokens, &item.CachedPromptTokens, &item.Cost, &item.IsBilled, &charged, &item.Status); err != nil {
			return nil, fmt.Errorf("scan self usage: %w", err)
		}
		if charged.Valid {
			item.ChargedAmount = &charged.String
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate self usage: %w", err)
	}
	return items, nil
}
