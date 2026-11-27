import { describe, expect, it } from "vitest";
import {
  deriveUIState,
  isAPIKeyItem,
  isOperationStatus,
  needsPolling,
  readAPIKeys,
  type APIKeyItem,
} from "@/components/api-key-types";

const NOW = Date.parse("2026-07-15T10:00:00Z");

function item(overrides: Partial<APIKeyItem>): APIKeyItem {
  return {
    id: "a".repeat(32),
    name: "test",
    status: "pending",
    delivery_status: "not_ready",
    created_at: "2026-07-15T09:00:00Z",
    updated_at: "2026-07-15T09:00:00Z",
    ...overrides,
  };
}

describe("deriveUIState", () => {
  it("maps pending + non-failed operation to issuing", () => {
    expect(deriveUIState(item({}), undefined, NOW)).toBe("issuing");
    expect(deriveUIState(item({}), "pending", NOW)).toBe("issuing");
    expect(deriveUIState(item({}), "provisioning", NOW)).toBe("issuing");
    expect(deriveUIState(item({}), "retry_wait", NOW)).toBe("issuing");
  });
  it("maps pending + failed to issue_failed", () => {
    expect(deriveUIState(item({}), "failed", NOW)).toBe("issue_failed");
  });
  it("maps active + ready within window to claimable", () => {
    expect(deriveUIState(item({ status: "active", delivery_status: "ready", delivery_expires_at: "2026-07-15T10:10:00Z" }), "active", NOW)).toBe("claimable");
  });
  it("maps active + ready past expiry to delivery_expired", () => {
    expect(deriveUIState(item({ status: "active", delivery_status: "ready", delivery_expires_at: "2026-07-15T09:59:59Z" }), "active", NOW)).toBe("delivery_expired");
  });
  it("maps active + ready without expiry timestamp to delivery_expired (fail-closed)", () => {
    expect(deriveUIState(item({ status: "active", delivery_status: "ready" }), "active", NOW)).toBe("delivery_expired");
  });
  it("maps active + consumed to in_use", () => {
    expect(deriveUIState(item({ status: "active", delivery_status: "consumed" }), "active", NOW)).toBe("in_use");
  });
  it("maps active + expired to delivery_expired", () => {
    expect(deriveUIState(item({ status: "active", delivery_status: "expired" }), "active", NOW)).toBe("delivery_expired");
  });
  it("maps active + not_ready to delivery_expired (fail-closed, revoke-and-recreate)", () => {
    expect(deriveUIState(item({ status: "active", delivery_status: "not_ready" }), "active", NOW)).toBe("delivery_expired");
  });
  it("maps revocation_pending to revoking regardless of delivery", () => {
    expect(deriveUIState(item({ status: "revocation_pending", delivery_status: "expired" }), "revocation_pending", NOW)).toBe("revoking");
  });
  it("maps revoked to revoked", () => {
    expect(deriveUIState(item({ status: "revoked", delivery_status: "expired" }), "revoked", NOW)).toBe("revoked");
  });
});

describe("needsPolling", () => {
  it("polls only issuing and revoking", () => {
    expect(needsPolling("issuing")).toBe(true);
    expect(needsPolling("revoking")).toBe(true);
    expect(needsPolling("claimable")).toBe(false);
    expect(needsPolling("in_use")).toBe(false);
    expect(needsPolling("issue_failed")).toBe(false);
    expect(needsPolling("delivery_expired")).toBe(false);
    expect(needsPolling("revoked")).toBe(false);
  });
});

describe("isAPIKeyItem", () => {
  it("accepts pending items without display fields", () => {
    expect(isAPIKeyItem(item({}))).toBe(true);
  });
  it("accepts active items with delivery fields", () => {
    expect(isAPIKeyItem(item({ status: "active", delivery_status: "ready", key_prefix: "sk-una-12345", key_suffix: "abcdefgh", delivery_expires_at: "2026-07-15T10:10:00Z" }))).toBe(true);
  });
  it("rejects legacy sync_status-era items missing delivery_status", () => {
    const legacy = { ...item({}), delivery_status: undefined };
    expect(isAPIKeyItem(legacy)).toBe(false);
  });
  it("rejects unknown status values (fail-closed)", () => {
    expect(isAPIKeyItem(item({ status: "ready" as never }))).toBe(false);
    expect(isAPIKeyItem(item({ delivery_status: "unknown" as never }))).toBe(false);
  });
  it("rejects malformed ids (fail-closed, matches BFF route validation)", () => {
    expect(isAPIKeyItem(item({ id: "not-a-key-id" }))).toBe(false);
    expect(isAPIKeyItem(item({ id: "A1B2C3D4E5F6A7B8C9D0E1F2A3B4C5D6" }))).toBe(false);
    expect(isAPIKeyItem(item({ id: "a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5" }))).toBe(false);
    expect(isAPIKeyItem(item({ id: "../a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6" }))).toBe(false);
  });
  it("rejects non-objects", () => {
    expect(isAPIKeyItem(null)).toBe(false);
    expect(isAPIKeyItem("x")).toBe(false);
  });
});

describe("isOperationStatus", () => {
  it("accepts the seven projected values and rejects others", () => {
    for (const value of ["pending", "provisioning", "retry_wait", "failed", "active", "revocation_pending", "revoked"]) {
      expect(isOperationStatus(value)).toBe(true);
    }
    expect(isOperationStatus("synced")).toBe(false);
    expect(isOperationStatus(undefined)).toBe(false);
  });
});

describe("readAPIKeys", () => {
  it("rejects the whole payload when any row is invalid or the shape is wrong", () => {
    expect(readAPIKeys({ api_keys: [item({}), { id: 1 }] })).toBeNull();
    expect(readAPIKeys({ api_keys: "nope" })).toBeNull();
    expect(readAPIKeys(null)).toBeNull();
  });
});
