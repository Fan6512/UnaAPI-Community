ALTER TABLE image_api_reservations
  DROP CHECK image_api_reservations_chk_1,
  ADD COLUMN fixed_image JSON NULL AFTER frozen_pricing,
  ADD CONSTRAINT chk_image_reservation_amounts
    CHECK (
      (fixed_image IS NULL AND sale_amount = 0.5000 AND procurement_amount = 0.1000)
      OR (fixed_image IS NOT NULL AND JSON_TYPE(fixed_image) = 'OBJECT'
          AND BINARY COALESCE(JSON_UNQUOTE(JSON_EXTRACT(fixed_image,'$.contract.scope')),'') = 'real'
          AND sale_amount > 0 AND procurement_amount >= 0)
    ),
  ADD KEY idx_image_reservation_stale (state, updated_at, request_id);
