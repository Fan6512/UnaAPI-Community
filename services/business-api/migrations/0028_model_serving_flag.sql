-- Model-level serving intent is independent from admission lifecycle.
ALTER TABLE model_pricing
  ADD COLUMN serving BOOLEAN NOT NULL DEFAULT TRUE AFTER status;

CREATE INDEX idx_model_pricing_catalog ON model_pricing(status, v1_status, serving, model);
