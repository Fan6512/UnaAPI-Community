import { expect, it, vi } from "vitest";
vi.mock("next/navigation", () => ({ redirect: (path: string) => { throw new Error(path); } }));
import CheckoutPage from "@/app/console/checkout/page";
it("sends old cashier links to the embedded recharge section", async () => {
  await expect(CheckoutPage()).rejects.toThrow("/console/billing#recharge");
});
