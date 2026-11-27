// @vitest-environment node
import { describe, expect, it } from "vitest";
import { navigationForRole, isRoleAllowed } from "@/lib/permissions";

describe("admin role matrix", () => {
  it.each([
    ["viewer", "viewer", true], ["viewer", "admin", false],
    ["admin", "viewer", true], ["admin", "admin", true],
  ] as const)("%s requiring %s => %s", (role, minimum, expected) => {
    expect(isRoleAllowed(role, minimum)).toBe(expected);
  });

  it("keeps privileged pages out of viewer navigation", () => {
    const viewerKeys = navigationForRole("viewer").map((item) => item.key);
    expect(viewerKeys).toContain("logs");
    for (const key of ["settings", "agents", "withdrawals"]) {
      expect(viewerKeys).not.toContain(key);
      expect(navigationForRole("admin").some((item) => item.key === key)).toBe(true);
    }
  });
});
