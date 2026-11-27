package mysqlrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

const pricingColumnsWithRevision = pricingColumns + ",revision"

func scanVersionedPricing(row rowScanner) (billing.VersionedModelPricing, error) {
	var value billing.ModelPricing
	var policy []byte
	var revision uint64
	var input, output, unit, cacheRatio, costInput, costOutput, costUnit, costCacheRatio sql.NullString
	err := row.Scan(&value.ID, &value.Model, &value.DisplayName, &value.Provider, &value.Type, &value.Unit, &input, &output, &unit, &cacheRatio, &costInput, &costOutput, &costUnit, &costCacheRatio, &value.V1Status, &value.Status, &value.Serving, &value.CreatedAt, &value.UpdatedAt, &policy, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return billing.VersionedModelPricing{}, billing.ErrNotFound
	}
	if err != nil {
		return billing.VersionedModelPricing{}, fmt.Errorf("scan versioned model pricing: %w", err)
	}
	if len(policy) != 0 && json.Unmarshal(policy, &value.SalesPolicy) != nil || value.SalesPolicy.Validate() != nil {
		return billing.VersionedModelPricing{}, billing.ErrValidation
	}
	if value.InputPrice, err = scanNullablePrice(input, billing.MaxUnitPrice); err != nil {
		return billing.VersionedModelPricing{}, err
	}
	if value.OutputPrice, err = scanNullablePrice(output, billing.MaxUnitPrice); err != nil {
		return billing.VersionedModelPricing{}, err
	}
	if value.UnitPrice, err = scanNullablePrice(unit, billing.MaxUnitPrice); err != nil {
		return billing.VersionedModelPricing{}, err
	}
	if !cacheRatio.Valid {
		return billing.VersionedModelPricing{}, fmt.Errorf("%w: cache_hit_ratio is NULL", billing.ErrValidation)
	}
	if value.CacheHitRatio, err = billing.ParseRatio(cacheRatio.String); err != nil {
		return billing.VersionedModelPricing{}, err
	}
	if value.CostInputPrice, err = scanNullablePrice(costInput, billing.MaxUnitPrice); err != nil {
		return billing.VersionedModelPricing{}, err
	}
	if value.CostOutputPrice, err = scanNullablePrice(costOutput, billing.MaxUnitPrice); err != nil {
		return billing.VersionedModelPricing{}, err
	}
	if value.CostUnitPrice, err = scanNullablePrice(costUnit, billing.MaxUnitPrice); err != nil {
		return billing.VersionedModelPricing{}, err
	}
	if costCacheRatio.Valid {
		parsed, parseErr := billing.ParseRatio(costCacheRatio.String)
		if parseErr != nil {
			return billing.VersionedModelPricing{}, parseErr
		}
		value.CostCacheHitRatio = &parsed
	}
	return billing.VersionedModelPricing{Pricing: value, Revision: revision}, nil
}

func (r *Repository) ListAdminPricing(ctx context.Context, query billing.AdminPricingQuery) (billing.AdminPricingPage, error) {
	where := make([]string, 0, 2)
	args := make([]any, 0, 5)
	if query.Search != "" {
		where = append(where, "(model LIKE ? OR display_name LIKE ? OR provider LIKE ?)")
		pattern := "%" + query.Search + "%"
		args = append(args, pattern, pattern, pattern)
	}
	if query.Status != "" {
		where = append(where, "status=?")
		args = append(args, string(query.Status))
	}
	clause := ""
	if len(where) > 0 {
		clause = " WHERE " + strings.Join(where, " AND ")
	}

	var total int64
	if err := r.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM model_pricing"+clause, args...).Scan(&total); err != nil {
		return billing.AdminPricingPage{}, fmt.Errorf("count admin pricing: %w", err)
	}
	offset := (query.Page - 1) * query.PageSize
	listArgs := append(append([]any{}, args...), query.PageSize, offset)
	rows, err := r.db.QueryContext(ctx, "SELECT "+pricingColumnsWithRevision+" FROM model_pricing"+clause+" ORDER BY updated_at DESC,model ASC LIMIT ? OFFSET ?", listArgs...)
	if err != nil {
		return billing.AdminPricingPage{}, fmt.Errorf("list admin pricing: %w", err)
	}
	defer rows.Close()
	items := make([]billing.VersionedModelPricing, 0)
	for rows.Next() {
		item, scanErr := scanVersionedPricing(rows)
		if scanErr != nil {
			return billing.AdminPricingPage{}, scanErr
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return billing.AdminPricingPage{}, fmt.Errorf("iterate admin pricing: %w", err)
	}
	rows.Close()
	for i := range items {
		value, err := r.pricingSwitchView(ctx, items[i])
		if err != nil {
			return billing.AdminPricingPage{}, err
		}
		items[i] = value
	}
	return billing.AdminPricingPage{Items: items, Page: query.Page, PageSize: query.PageSize, Total: total}, nil
}

func (r *Repository) GetAdminPricing(ctx context.Context, model string) (billing.VersionedModelPricing, error) {
	value, err := scanVersionedPricing(r.db.QueryRowContext(ctx, "SELECT "+pricingColumnsWithRevision+" FROM model_pricing WHERE model=? LIMIT 1", model))
	if err != nil {
		return value, err
	}
	return r.pricingSwitchView(ctx, value)
}

func (r *Repository) PricingRevisions(ctx context.Context, model string, limit int) ([]billing.ModelPricingRevision, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id,model,revision,snapshot,changed_by,reason,idempotency_key,created_at FROM model_pricing_revisions WHERE model=? ORDER BY revision DESC LIMIT ?`, model, limit)
	if err != nil {
		return nil, fmt.Errorf("list pricing revisions: %w", err)
	}
	defer rows.Close()
	out := make([]billing.ModelPricingRevision, 0)
	for rows.Next() {
		var item billing.ModelPricingRevision
		var changedBy, idempotency sql.NullString
		if err := rows.Scan(&item.ID, &item.Model, &item.Revision, &item.Snapshot, &changedBy, &item.Reason, &idempotency, &item.CreatedAt); err != nil {
			return nil, err
		}
		if changedBy.Valid {
			value := changedBy.String
			item.ChangedBy = &value
		}
		if idempotency.Valid {
			item.IdempotencyKey = idempotency.String
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *Repository) ApplyPricingMutation(ctx context.Context, mutation billing.PricingMutation) (billing.VersionedModelPricing, error) {
	if mutation.Actor.UserID == "" || mutation.RequestHash == "" || mutation.IdempotencyKey == "" || mutation.Reason == "" {
		return billing.VersionedModelPricing{}, billing.ErrValidation
	}
	scope := "billing.model.update"
	resourceType := "model_pricing"
	if mutation.Create {
		scope = "billing.model.create"
	}
	if mutation.Serving != nil {
		resourceType = "model"
		if *mutation.Serving {
			scope = "billing.model.recover"
		} else {
			scope = "billing.model.takedown"
		}
	}
	at := mutation.At.UTC().Truncate(time.Second)
	isolation := sql.LevelSerializable
	if !mutation.Create {
		// Explicit Model -> Channel -> Mapping locks avoid reverse implicit range locks.
		isolation = sql.LevelReadCommitted
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: isolation})
	if err != nil {
		return billing.VersionedModelPricing{}, fmt.Errorf("begin admin pricing mutation: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	receiptID, err := billing.NewID()
	if err != nil {
		return billing.VersionedModelPricing{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO admin_command_receipts(id,actor_user_id,command_scope,idempotency_key,request_hash,resource_type,resource_id,outcome,expires_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,'processing',?,?,?)`,
		receiptID, mutation.Actor.UserID, scope, mutation.IdempotencyKey, mutation.RequestHash, resourceType, mutation.Pricing.Model, at.Add(24*time.Hour), at, at)
	if isDuplicateKey(err) {
		_ = tx.Rollback()
		return r.replayPricingMutation(ctx, mutation.Actor.UserID, scope, mutation.IdempotencyKey, mutation.RequestHash)
	}
	if err != nil {
		return billing.VersionedModelPricing{}, fmt.Errorf("insert admin pricing receipt: %w", err)
	}

	if mutation.ManualImageContract != nil && mutation.ManualImageContract.ValidateWriteSources() != nil {
		return billing.VersionedModelPricing{}, billing.ErrValidation
	}
	var before *billing.VersionedModelPricing
	var result billing.VersionedModelPricing
	if mutation.Create {
		if mutation.ExpectedRevision != 0 || mutation.Pricing.V1Status != billing.V1Candidate {
			return billing.VersionedModelPricing{}, billing.ErrValidation
		}
		existing, findErr := scanVersionedPricing(tx.QueryRowContext(ctx, "SELECT "+pricingColumnsWithRevision+" FROM model_pricing WHERE model=? LIMIT 1 FOR UPDATE", mutation.Pricing.Model))
		if findErr == nil {
			return billing.VersionedModelPricing{}, &billing.PricingRevisionConflictError{CurrentRevision: existing.Revision}
		}
		if !errors.Is(findErr, billing.ErrNotFound) {
			return billing.VersionedModelPricing{}, findErr
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO model_pricing(id,model,display_name,provider,type,pricing_unit,input_price,output_price,unit_price,cache_hit_ratio,cost_input_price,cost_output_price,cost_unit_price,cost_cache_hit_ratio,v1_status,status,revision,created_at,updated_at,sales_policy) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,1,?,?,?)`,
			mutation.Pricing.ID, mutation.Pricing.Model, mutation.Pricing.DisplayName, mutation.Pricing.Provider, string(mutation.Pricing.Type), string(mutation.Pricing.Unit), nullablePriceString(mutation.Pricing.InputPrice), nullablePriceString(mutation.Pricing.OutputPrice), nullablePriceString(mutation.Pricing.UnitPrice), mutation.Pricing.CacheHitRatio.String(), nullablePriceString(mutation.Pricing.CostInputPrice), nullablePriceString(mutation.Pricing.CostOutputPrice), nullablePriceString(mutation.Pricing.CostUnitPrice), nullableRatioString(mutation.Pricing.CostCacheHitRatio), string(mutation.Pricing.V1Status), string(mutation.Pricing.Status), at, at, salesPolicyJSON(mutation.Pricing.SalesPolicy))
		if isDuplicateKey(err) {
			return billing.VersionedModelPricing{}, billing.ErrPricingRevisionConflict
		}
		if err != nil {
			return billing.VersionedModelPricing{}, fmt.Errorf("insert admin model pricing: %w", err)
		}
		result = billing.VersionedModelPricing{Pricing: mutation.Pricing, Revision: 1}
		result.Pricing.Serving = true
		if mutation.Pricing.Type == billing.TypeImage {
			if _, err := tx.ExecContext(ctx, `UPDATE model_pricing SET serving=FALSE WHERE id=?`, mutation.Pricing.ID); err != nil {
				return billing.VersionedModelPricing{}, err
			}
			result.Pricing.Serving = false
		}
		if mutation.ImageCandidateMapping != nil {
			mapping := *mutation.ImageCandidateMapping
			if mapping.Model != result.Pricing.Model || mapping.CostRatio != billing.FullPrice || mapping.Validate() != nil {
				return billing.VersionedModelPricing{}, billing.ErrValidation
			}
			if err := tx.QueryRowContext(ctx, `SELECT name FROM upstream_channels WHERE id=? FOR UPDATE`, mapping.ChannelID).Scan(&mapping.ChannelName); err != nil {
				return billing.VersionedModelPricing{}, err
			}
			if err := requireWritableChannelTx(ctx, tx, mapping.ChannelID); err != nil {
				return billing.VersionedModelPricing{}, err
			}
			if err := requireConsistentChannelRoutingTx(ctx, tx, mapping.ChannelID, "", mapping.Priority, mapping.Weight); err != nil {
				return billing.VersionedModelPricing{}, err
			}
			if mapping.Status != billing.MappingDisabled || !mapping.DeclaresImageCapabilities() ||
				!mapping.HasPlannedImageContract() {
				return billing.VersionedModelPricing{}, billing.ErrValidation
			}
			if mapping.HasImageAdapterAttestation() {
				return billing.VersionedModelPricing{}, billing.ErrPublicationUnavailable
			}
			if err := validateImageMappingWriteTx(ctx, tx, result.Pricing, mapping, false); err != nil {
				return billing.VersionedModelPricing{}, err
			}
			mapping.ID, err = billing.NewID()
			if err != nil {
				return billing.VersionedModelPricing{}, err
			}
			if err := insertAdminMappingTx(ctx, tx, mapping, at); err != nil {
				return billing.VersionedModelPricing{}, err
			}
		}
		result.Pricing.CreatedAt, result.Pricing.UpdatedAt = at, at
	} else {
		current, findErr := scanVersionedPricing(tx.QueryRowContext(ctx, "SELECT "+pricingColumnsWithRevision+" FROM model_pricing WHERE model=? LIMIT 1 FOR UPDATE", mutation.Pricing.Model))
		if findErr != nil {
			return billing.VersionedModelPricing{}, findErr
		}
		if current.Revision != mutation.ExpectedRevision {
			return billing.VersionedModelPricing{}, &billing.PricingRevisionConflictError{CurrentRevision: current.Revision}
		}
		if err := guardDirectSalesWriteTx(ctx, tx, current.Pricing, mutation.Pricing); err != nil {
			return billing.VersionedModelPricing{}, err
		}
		if err := guardImagePriceTx(ctx, tx, current.Pricing, mutation.Pricing); err != nil {
			return billing.VersionedModelPricing{}, err
		}
		if current.Pricing.Type == billing.TypeImage && mutation.Serving != nil && *mutation.Serving {
			if current.Pricing.V1Status != billing.V1Enabled {
				return billing.VersionedModelPricing{}, billing.ErrValidation
			}
			rows, err := tx.QueryContext(ctx, "SELECT "+mappingColumns+" FROM channel_mappings WHERE model=?", current.Pricing.Model)
			if err != nil {
				return billing.VersionedModelPricing{}, err
			}
			var mappings []billing.ChannelMapping
			for rows.Next() {
				m, e := scanMapping(rows)
				if e != nil {
					rows.Close()
					return billing.VersionedModelPricing{}, e
				}
				if !m.ImageConfigurationOnly() {
					mappings = append(mappings, m)
				}
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return billing.VersionedModelPricing{}, err
			}
			if len(mappings) == 0 {
				return billing.VersionedModelPricing{}, billing.ErrValidation
			}
			for _, m := range mappings {
				if !m.ImageProtocolRunnable() {
					return billing.VersionedModelPricing{}, billing.ErrPublicationUnavailable
				}
				if err := validateImageMappingTx(ctx, tx, current.Pricing, m); err != nil {
					return billing.VersionedModelPricing{}, err
				}
				if m.HasImageAdapterAttestation() {
					var ack bool
					err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM channel_mappings m JOIN upstream_channels c ON c.id=m.channel_id
 JOIN channel_mirror_operations o ON o.id=m.confirmed_mirror_operation_id AND o.mapping_id=m.id
 WHERE m.id=? AND m.status='active' AND c.status='active' AND o.status='applied'
 AND m.synced_version=m.desired_version AND c.synced_version=c.desired_version
 AND o.mapping_version=m.desired_version AND o.channel_version=c.desired_version AND o.remote_channel_id=m.newapi_channel_id)`, m.ID).Scan(&ack)
					if err != nil {
						return billing.VersionedModelPricing{}, err
					}
					if !ack {
						return billing.VersionedModelPricing{}, billing.ErrPublicationUnavailable
					}
				}
			}
		}
		if err := billing.ValidateExecutionPricingTransition(current.Pricing, mutation.Pricing); err != nil {
			return billing.VersionedModelPricing{}, err
		}
		before = &current
		next := current.Revision + 1
		res, updateErr := tx.ExecContext(ctx, `UPDATE model_pricing SET display_name=?,provider=?,type=?,pricing_unit=?,input_price=?,output_price=?,unit_price=?,cache_hit_ratio=?,cost_input_price=?,cost_output_price=?,cost_unit_price=?,cost_cache_hit_ratio=?,status=?,serving=COALESCE(?,serving),revision=?,updated_at=?,sales_policy=? WHERE id=? AND revision=?`,
			mutation.Pricing.DisplayName, mutation.Pricing.Provider, string(mutation.Pricing.Type), string(mutation.Pricing.Unit), nullablePriceString(mutation.Pricing.InputPrice), nullablePriceString(mutation.Pricing.OutputPrice), nullablePriceString(mutation.Pricing.UnitPrice), mutation.Pricing.CacheHitRatio.String(), nullablePriceString(mutation.Pricing.CostInputPrice), nullablePriceString(mutation.Pricing.CostOutputPrice), nullablePriceString(mutation.Pricing.CostUnitPrice), nullableRatioString(mutation.Pricing.CostCacheHitRatio), string(mutation.Pricing.Status), mutation.Serving, next, at, salesPolicyJSON(mutation.Pricing.SalesPolicy), current.Pricing.ID, current.Revision)
		if updateErr != nil {
			return billing.VersionedModelPricing{}, fmt.Errorf("update admin model pricing: %w", updateErr)
		}
		affected, rowsErr := res.RowsAffected()
		if rowsErr != nil {
			return billing.VersionedModelPricing{}, rowsErr
		}
		if affected != 1 {
			return billing.VersionedModelPricing{}, billing.ErrPricingRevisionConflict
		}
		result = billing.VersionedModelPricing{Pricing: mutation.Pricing, Revision: next}
		result.Pricing.ID, result.Pricing.V1Status, result.Pricing.Serving, result.Pricing.CreatedAt, result.Pricing.UpdatedAt = current.Pricing.ID, current.Pricing.V1Status, current.Pricing.Serving, current.Pricing.CreatedAt, at
		if mutation.Serving != nil {
			result.Pricing.Serving = *mutation.Serving
		}
	}
	// 已启用模型的配置修订必须与其全部执行映射同事务排队，不能只保存人民币售价。
	syncPricing := before != nil && before.Pricing.V1Status == billing.V1Enabled && result.Pricing.Type == billing.TypeText && result.Pricing.Unit == billing.PerToken
	if mutation.Serving != nil || syncPricing {
		// Mapping writers take a shared model lock before their Channel lock.
		channels, lockErr := tx.QueryContext(ctx, `SELECT c.id FROM upstream_channels c WHERE c.id IN (SELECT channel_id FROM channel_mappings WHERE model=?) ORDER BY c.id FOR UPDATE`, result.Pricing.Model)
		if lockErr != nil {
			return billing.VersionedModelPricing{}, lockErr
		}
		var channelIDs []string
		for channels.Next() {
			var id string
			if lockErr = channels.Scan(&id); lockErr != nil {
				channels.Close()
				return billing.VersionedModelPricing{}, lockErr
			}
			channelIDs = append(channelIDs, id)
		}
		lockErr = channels.Err()
		channels.Close()
		if lockErr != nil {
			return billing.VersionedModelPricing{}, lockErr
		}
		rows, queryErr := tx.QueryContext(ctx, `SELECT id,newapi_channel_id,desired_version FROM channel_mappings m WHERE model=? AND NOT `+imageConfigurationOnlySQL+` ORDER BY id ASC FOR UPDATE`, result.Pricing.Model)
		if queryErr != nil {
			return billing.VersionedModelPricing{}, fmt.Errorf("list model mappings for serving fanout: %w", queryErr)
		}
		type servingMapping struct {
			id              string
			newAPIChannelID sql.NullInt64
			desiredVersion  uint64
		}
		mappings := make([]servingMapping, 0)
		for rows.Next() {
			var mapping servingMapping
			if scanErr := rows.Scan(&mapping.id, &mapping.newAPIChannelID, &mapping.desiredVersion); scanErr != nil {
				rows.Close()
				return billing.VersionedModelPricing{}, scanErr
			}
			mappings = append(mappings, mapping)
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			rows.Close()
			return billing.VersionedModelPricing{}, rowsErr
		}
		rows.Close()
		// 已按原顺序持有全部 Channel/Mapping 锁，再核对 State；失败回滚整个 fanout。
		for _, channelID := range channelIDs {
			if err = requireWritableChannelTx(ctx, tx, channelID); err != nil {
				return billing.VersionedModelPricing{}, err
			}
		}

		mappingResults := make([]billing.ServingMappingResult, 0, len(mappings))
		for _, mapping := range mappings {
			if syncPricing || before != nil && mutation.Serving != nil && before.Pricing.Serving != *mutation.Serving {
				if _, updateErr := tx.ExecContext(ctx, `UPDATE channel_mappings SET desired_version=desired_version+1,updated_at=? WHERE id=? AND desired_version=?`, at, mapping.id, mapping.desiredVersion); updateErr != nil {
					return billing.VersionedModelPricing{}, updateErr
				}
				mapping.desiredVersion++
				if _, updateErr := tx.ExecContext(ctx, `UPDATE upstream_channels SET synced_version=NULL WHERE id=(SELECT channel_id FROM channel_mappings WHERE id=?)`, mapping.id); updateErr != nil {
					return billing.VersionedModelPricing{}, updateErr
				}
			}
			eventID, idErr := billing.NewID()
			if idErr != nil {
				return billing.VersionedModelPricing{}, idErr
			}
			payload, marshalErr := json.Marshal(map[string]any{"mapping_id": mapping.id, "desired_version": mapping.desiredVersion, "receipt_id": receiptID})
			if marshalErr != nil {
				return billing.VersionedModelPricing{}, marshalErr
			}
			if _, execErr := tx.ExecContext(ctx, `INSERT INTO outbox_events(id,aggregate_type,aggregate_id,event_type,payload,status,attempts,available_at,created_at) VALUES(?,'channel_mapping',?,'billing.channel_mirror.requested',?,'pending',0,?,?)`, eventID, mapping.id, payload, at, at); execErr != nil {
				return billing.VersionedModelPricing{}, fmt.Errorf("queue serving mirror fanout: %w", execErr)
			}
			var channelID *uint64
			if mapping.newAPIChannelID.Valid {
				value := uint64(mapping.newAPIChannelID.Int64)
				channelID = &value
			}
			mappingResults = append(mappingResults, billing.ServingMappingResult{MappingID: mapping.id, NewAPIChannelID: channelID, ErrorCode: "MIRROR_PENDING"})
		}
		result.ServingResult = &billing.ServingResult{State: "partially_applied", Mappings: mappingResults, Converging: len(mappingResults) > 0}
	}

	snapshot, err := json.Marshal(billing.ProjectAdminPricing(result))
	if err != nil {
		return billing.VersionedModelPricing{}, fmt.Errorf("marshal pricing snapshot: %w", err)
	}
	revisionID, err := billing.NewID()
	if err != nil {
		return billing.VersionedModelPricing{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO model_pricing_revisions(id,model,revision,snapshot,changed_by,reason,idempotency_key,created_at) VALUES(?,?,?,?,?,?,?,?)`, revisionID, result.Pricing.Model, result.Revision, snapshot, mutation.Actor.UserID, mutation.Reason, mutation.IdempotencyKey, at)
	if err != nil {
		return billing.VersionedModelPricing{}, fmt.Errorf("insert pricing revision: %w", err)
	}

	beforeJSON := []byte(`{}`)
	if before != nil {
		beforeJSON, err = json.Marshal(billing.ProjectAdminPricing(*before))
		if err != nil {
			return billing.VersionedModelPricing{}, err
		}
	}
	action := "model_pricing.update"
	if mutation.Create {
		action = "model_pricing.create"
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(actor_user_id,actor_role,action,resource_type,resource_id,reason,idempotency_key,outcome,resource_version,before_json,after_json,request_id,ip,created_at) VALUES(?,?,?,?,?,?,?,'succeeded',?,?,?,?,?,?)`,
		mutation.Actor.UserID, mutation.Actor.Role, action, "model_pricing", result.Pricing.Model, mutation.Reason, mutation.IdempotencyKey, result.Revision, beforeJSON, snapshot, nullAdminString(mutation.Actor.RequestID), nullAdminString(mutation.Actor.IP), at)
	if err != nil {
		return billing.VersionedModelPricing{}, fmt.Errorf("insert pricing audit: %w", err)
	}

	responseJSON, err := json.Marshal(result)
	if err != nil {
		return billing.VersionedModelPricing{}, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE admin_command_receipts SET outcome='succeeded',response_json=?,updated_at=? WHERE id=? AND outcome='processing'`, responseJSON, at, receiptID)
	if err != nil {
		return billing.VersionedModelPricing{}, fmt.Errorf("complete admin pricing receipt: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil || affected != 1 {
		return billing.VersionedModelPricing{}, fmt.Errorf("complete admin pricing receipt: affected=%d err=%w", affected, err)
	}
	if err := tx.Commit(); err != nil {
		return billing.VersionedModelPricing{}, fmt.Errorf("commit admin pricing mutation: %w", err)
	}
	if result.ServingResult != nil {
		servingResult, convergenceErr := r.waitForServingMirror(ctx, receiptID, result.Pricing.Model, len(result.ServingResult.Mappings), 3*time.Second)
		var convergence *billing.ServingConvergenceError
		if convergenceErr != nil && !errors.As(convergenceErr, &convergence) {
			return result, convergenceErr
		}
		result.ServingResult = &servingResult
		if err := r.updatePricingReceiptResponse(ctx, receiptID, result); err != nil {
			return result, err
		}
		if convergenceErr != nil {
			return result, convergenceErr
		}
	}
	return result, nil
}

func (r *Repository) waitForServingMirror(ctx context.Context, receiptID, model string, expected int, timeout time.Duration) (billing.ServingResult, error) {
	deadline := time.Now().Add(timeout)
	for {
		result, err := r.servingMirrorResult(ctx, receiptID, expected)
		if err != nil {
			return billing.ServingResult{}, err
		}
		if !result.Converging {
			return result, nil
		}
		if time.Now().After(deadline) {
			pending := 0
			for _, mapping := range result.Mappings {
				if !mapping.Pushed {
					pending++
				}
			}
			return result, &billing.ServingConvergenceError{Model: model, Pending: pending}
		}
		select {
		case <-ctx.Done():
			return result, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (r *Repository) servingMirrorResult(ctx context.Context, receiptID string, expected int) (billing.ServingResult, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT m.id,m.newapi_channel_id,o.status FROM outbox_events o JOIN channel_mappings m ON m.id=o.aggregate_id WHERE o.aggregate_type='channel_mapping' AND o.event_type='billing.channel_mirror.requested' AND JSON_UNQUOTE(JSON_EXTRACT(o.payload,'$.receipt_id'))=? ORDER BY m.id ASC`, receiptID)
	if err != nil {
		return billing.ServingResult{}, fmt.Errorf("list serving mirror results: %w", err)
	}
	defer rows.Close()
	result := billing.ServingResult{State: "applied", Mappings: make([]billing.ServingMappingResult, 0, expected)}
	for rows.Next() {
		var mapping billing.ServingMappingResult
		var channelID sql.NullInt64
		var status string
		if err := rows.Scan(&mapping.MappingID, &channelID, &status); err != nil {
			return billing.ServingResult{}, err
		}
		if channelID.Valid {
			value := uint64(channelID.Int64)
			mapping.NewAPIChannelID = &value
		}
		mapping.Pushed = status == "completed"
		if !mapping.Pushed {
			mapping.ErrorCode = "MIRROR_PENDING"
			if status == "dead_letter" {
				mapping.ErrorCode = "MIRROR_FAILED"
			}
			result.State, result.Converging = "partially_applied", true
		}
		result.Mappings = append(result.Mappings, mapping)
	}
	if err := rows.Err(); err != nil {
		return billing.ServingResult{}, err
	}
	if len(result.Mappings) != expected {
		result.State, result.Converging = "partially_applied", true
	}
	return result, nil
}

func (r *Repository) updatePricingReceiptResponse(ctx context.Context, receiptID string, result billing.VersionedModelPricing) error {
	response, err := json.Marshal(result)
	if err != nil {
		return err
	}
	res, err := r.db.ExecContext(ctx, `UPDATE admin_command_receipts SET response_json=?,updated_at=? WHERE id=? AND outcome='succeeded'`, response, time.Now().UTC(), receiptID)
	if err != nil {
		return fmt.Errorf("update serving receipt response: %w", err)
	}
	affected, err := res.RowsAffected()
	if err == nil && affected == 0 {
		// MySQL reports changed rows; an identical same-second receipt retry changes none.
		var matched int
		if err = r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM admin_command_receipts WHERE id=? AND outcome='succeeded' AND response_json=CAST(? AS JSON)`, receiptID, string(response)).Scan(&matched); err == nil && matched == 1 {
			return nil
		}
	}
	if err != nil || affected != 1 {
		return fmt.Errorf("update serving receipt response: affected=%d err=%w", affected, err)
	}
	return nil
}

func (r *Repository) replayPricingMutation(ctx context.Context, actorUserID, scope, idempotencyKey, requestHash string) (billing.VersionedModelPricing, error) {
	result, found, err := r.lookupPricingMutationReceipt(ctx, actorUserID, scope, idempotencyKey, requestHash)
	if !found && err == nil {
		return billing.VersionedModelPricing{}, billing.ErrPricingIdempotencyConflict
	}
	return result, err
}

func (r *Repository) ReplayServingMutation(ctx context.Context, actorUserID string, serving bool, idempotencyKey, requestHash string) (billing.VersionedModelPricing, bool, error) {
	scope := "billing.model.takedown"
	if serving {
		scope = "billing.model.recover"
	}
	return r.lookupPricingMutationReceipt(ctx, actorUserID, scope, idempotencyKey, requestHash)
}

func (r *Repository) RetryServingMirror(ctx context.Context, actorUserID, model string, serving bool, originalIdempotencyKey string) (billing.VersionedModelPricing, error) {
	if strings.TrimSpace(actorUserID) == "" || strings.TrimSpace(model) == "" || strings.TrimSpace(originalIdempotencyKey) == "" {
		return billing.VersionedModelPricing{}, billing.ErrValidation
	}
	scope := "billing.model.takedown"
	if serving {
		scope = "billing.model.recover"
	}
	var receiptID string
	var response []byte
	err := r.db.QueryRowContext(ctx, `SELECT id,response_json FROM admin_command_receipts WHERE actor_user_id=? AND command_scope=? AND idempotency_key=? LIMIT 1`, actorUserID, scope, originalIdempotencyKey).Scan(&receiptID, &response)
	if errors.Is(err, sql.ErrNoRows) {
		return billing.VersionedModelPricing{}, billing.ErrNotFound
	}
	if err != nil {
		return billing.VersionedModelPricing{}, fmt.Errorf("read serving receipt for retry: %w", err)
	}
	var original billing.VersionedModelPricing
	if err := json.Unmarshal(response, &original); err != nil || original.ServingResult == nil {
		return billing.VersionedModelPricing{}, billing.ErrValidation
	}
	if original.Pricing.Model != model || original.Pricing.Serving != serving {
		return billing.VersionedModelPricing{}, billing.ErrPricingRevisionConflict
	}
	at := time.Now().UTC()
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return billing.VersionedModelPricing{}, fmt.Errorf("begin serving retry: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE outbox_events SET status='pending',attempts=0,available_at=?,locked_at=NULL,locked_by=NULL,processed_at=NULL,last_error=NULL WHERE event_type='billing.channel_mirror.requested' AND status IN ('pending','retry','dead_letter') AND JSON_UNQUOTE(JSON_EXTRACT(payload,'$.receipt_id'))=?`, at, receiptID); err != nil {
		return billing.VersionedModelPricing{}, fmt.Errorf("reactivate serving mirror retry: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return billing.VersionedModelPricing{}, fmt.Errorf("commit serving retry: %w", err)
	}
	result, convergenceErr := r.waitForServingMirror(ctx, receiptID, model, len(original.ServingResult.Mappings), 3*time.Second)
	original.ServingResult = &result
	if err := r.updatePricingReceiptResponse(ctx, receiptID, original); err != nil {
		return original, err
	}
	if convergenceErr != nil {
		return original, convergenceErr
	}
	return original, nil
}

func (r *Repository) lookupPricingMutationReceipt(ctx context.Context, actorUserID, scope, idempotencyKey, requestHash string) (billing.VersionedModelPricing, bool, error) {
	var storedHash, outcome string
	var response []byte
	err := r.db.QueryRowContext(ctx, `SELECT request_hash,outcome,response_json FROM admin_command_receipts WHERE actor_user_id=? AND command_scope=? AND idempotency_key=? LIMIT 1`, actorUserID, scope, idempotencyKey).Scan(&storedHash, &outcome, &response)
	if errors.Is(err, sql.ErrNoRows) {
		return billing.VersionedModelPricing{}, false, nil
	}
	if err != nil {
		return billing.VersionedModelPricing{}, false, fmt.Errorf("read admin pricing receipt: %w", err)
	}
	if storedHash != requestHash || outcome != "succeeded" || len(response) == 0 {
		return billing.VersionedModelPricing{}, true, billing.ErrPricingIdempotencyConflict
	}
	var result billing.VersionedModelPricing
	if err := json.Unmarshal(response, &result); err != nil {
		return billing.VersionedModelPricing{}, true, fmt.Errorf("decode admin pricing receipt: %w", err)
	}
	if result.ServingResult != nil && result.ServingResult.Converging {
		pending := 0
		for _, mapping := range result.ServingResult.Mappings {
			if !mapping.Pushed {
				pending++
			}
		}
		return result, true, &billing.ServingConvergenceError{Model: result.Pricing.Model, Pending: pending}
	}
	return result, true, nil
}

func nullAdminString(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return strings.TrimSpace(value)
}
