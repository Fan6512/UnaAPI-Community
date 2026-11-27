import React from "react";
import {afterEach,describe,expect,it,vi} from "vitest";
import {cleanup,render,screen} from "@testing-library/react";
import {ModelStatus} from "@/components/model-status";
const facts={data:[{model:"ready-model",configuration_status:"ready",reason:"CONFIGURED",runtime_status:"unverified"},{model:"paused-model",configuration_status:"paused",reason:"PAUSED",runtime_status:"unverified"},{model:"no-channel",configuration_status:"unavailable",reason:"NO_SYNCED_CHANNEL",runtime_status:"unverified"}]};
afterEach(()=>{cleanup();vi.unstubAllGlobals();});
describe("configuration facts without invented runtime PASS",()=>{
 it("shows paused and unmapped published models without hiding them or claiming live health",async()=>{
  vi.stubGlobal("fetch",vi.fn().mockResolvedValue(new Response(JSON.stringify(facts))));
  render(<ModelStatus/>);
  expect(await screen.findByText("ready-model")).toBeTruthy();expect(screen.getByText("paused-model")).toBeTruthy();expect(screen.getByText("no-channel")).toBeTruthy();
  expect(screen.getByText(/实际可用性待验证/)).toBeTruthy();expect(screen.queryByText("PASS")).toBeNull();
 });
 it("does not guess availability or show no models on dependency failure",async()=>{
  vi.stubGlobal("fetch",vi.fn().mockResolvedValue(new Response("{}",{status:503})));
  render(<ModelStatus/>);expect(await screen.findByRole("status")).toBeTruthy();expect(screen.queryByText("暂无已发布模型。")).toBeNull();
 });
});
