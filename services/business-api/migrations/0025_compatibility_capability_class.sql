-- v2.1 Phase 2: capability behavior is part of compatibility admission.
-- Existing records stay unverified and therefore cannot enter automatic canary.
ALTER TABLE model_compatibility_checks
  ADD COLUMN capability_class ENUM('text_only','vision','tool_calling','vision_tool_calling','unverified') NOT NULL DEFAULT 'unverified' AFTER adapter_protocol;
