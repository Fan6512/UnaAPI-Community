import {afterEach,describe,expect,it,vi} from "vitest";
import {cleanup,fireEvent,render,screen} from "@testing-library/react";
import {PricingEditor} from "@/components/models/models-client";
import {UnifiedOnboarding} from "@/components/channels/unified-onboarding";
import {updateModelPricingSchema} from "@/lib/schemas";
import type {AdminPricing} from "@/lib/model-types";

vi.mock("@/components/step-up-dialog",()=>({StepUpDialog:()=>null}));
afterEach(()=>{cleanup();vi.unstubAllGlobals()});

const policy={timezone:"Asia/Shanghai",start:"23:00",end:"06:00",multiplier:"0.5000"};
const model={model:"una-p22",display_name:"P22",provider:"una",type:"text",pricing_unit:"per_token",input_price:"0.000003",output_price:"0.000005",unit_price:null,cost_input_price:"0.000001",cost_output_price:"0.000001",cost_unit_price:null,cache_hit_ratio:"0.2500",cost_cache_hit_ratio:"1.0000",status:"active",revision:3,serving:true} as AdminPricing;

describe("P22 shared sales rule",()=>{
  it("accepts one canonical policy in the existing pricing BFF schema",()=>{
    const {model:_,revision,serving:__,...fields}=model;
    const result=updateModelPricingSchema.safeParse({...fields,expected_revision:revision,reason:"保存每日闲时售价",sales_policy:policy});
    expect(result.success).toBe(true);
    if(result.success)expect(result.data).toHaveProperty("sales_policy",policy);
  });
  it("offers rule and fixed-point text/cache preview in existing price editor",()=>{
    render(<PricingEditor role="admin" open target={model} onOpenChange={vi.fn()} onSaved={vi.fn()}/>);
    const enabled=screen.getByLabelText("启用每日闲时售价");
    expect(enabled).not.toBeChecked();
    fireEvent.click(enabled);
    expect(screen.getByLabelText("规则时区")).toHaveValue("Asia/Shanghai");
    expect(screen.getByLabelText("闲时开始")).toBeInTheDocument();
    expect(screen.getByLabelText("闲时结束")).toBeInTheDocument();
    expect(screen.getByText(/闲时输入：0.000002/)).toBeInTheDocument();
    expect(screen.getByText(/闲时输出：0.000003/)).toBeInTheDocument();
    expect(screen.getByText(/闲时缓存输入：0.000001/)).toBeInTheDocument();
  });
  it("reuses shared rule in unified model onboarding",async()=>{
    vi.stubGlobal("fetch",vi.fn(async(url:string)=>new Response(JSON.stringify(String(url).includes("/mappings")?{data:[]}:{data:{items:[{id:"ch1",name:"channel-1",provider:"test"}]}}))));
    render(<UnifiedOnboarding open modelOnly onOpenChange={vi.fn()} onSaved={vi.fn()}/>);
    await screen.findByRole("option", { name: "channel-1 · test" });
    fireEvent.change(screen.getByLabelText("选择已有渠道"), { target: { value: "ch1" } });
    fireEvent.click(await screen.findByText("高级：每日销售定价策略", { selector: "summary" }));
    expect(screen.getByLabelText("启用每日闲时售价")).not.toBeChecked();
  });
});
