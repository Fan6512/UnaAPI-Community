import { describe, expect, it } from "vitest";
import { pendingServingMappings, servingRetryTarget } from "@/components/models/models-client";

describe("pendingServingMappings", () => {
  it("keeps only mappings that still need mirror convergence", () => {
    expect(pendingServingMappings([
      { mapping_id: "mapping-a", newapi_channel_id: 41, pushed: true },
      { mapping_id: "mapping-b", newapi_channel_id: null, pushed: false, error_code: "MIRROR_PENDING" },
    ])).toEqual([
      { mapping_id: "mapping-b", newapi_channel_id: null, pushed: false, error_code: "MIRROR_PENDING" },
    ]);
  });

  it("treats a missing mappings array as empty", () => {
    expect(pendingServingMappings(undefined)).toEqual([]);
  });
});

describe("servingRetryTarget", () => {
  it("uses the authoritative target from the first command response", () => {
    expect(servingRetryTarget({ data: { serving: false } })).toBe(false);
    expect(servingRetryTarget({ data: { serving: true } })).toBe(true);
  });

  it("returns null when the response has no model projection", () => {
    expect(servingRetryTarget(null)).toBeNull();
  });
});
