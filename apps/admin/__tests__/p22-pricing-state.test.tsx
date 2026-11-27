import {afterEach,describe,expect,it,vi} from "vitest";
import {cleanup,fireEvent,render,screen,waitFor} from "@testing-library/react";
import {ModelsClient,PricingEditor} from "@/components/models/models-client";
import type {AdminPricing} from "@/lib/model-types";

vi.mock("@/components/step-up-dialog",()=>({StepUpDialog:({onVerified}:{onVerified:()=>void})=><button type="button" onClick={onVerified}>测试验证</button>}));
afterEach(()=>{cleanup();vi.unstubAllGlobals()});
const model={id:"p22-price",model:"una-p22-state",display_name:"P22状态",provider:"una",type:"text",pricing_unit:"per_token",input_price:"1.000000",output_price:"2.000000",unit_price:null,cost_input_price:"0.100000",cost_output_price:"0.100000",cost_unit_price:null,cache_hit_ratio:"1.0000",cost_cache_hit_ratio:"1.0000",status:"active",v1_status:"enabled",revision:4,serving:true,configuration_state:"configuring",effective_revision:3,created_at:"2026-10-25T00:00:00Z",updated_at:"2026-10-25T00:00:00Z"} as AdminPricing;

describe("P22 persisted price switching UI",()=>{
  it.each(["admin", "viewer"] as const)("shows effective and latest revisions in read-only details for %s", async role => {
    vi.stubGlobal("fetch", vi.fn(async (url: string) => new Response(JSON.stringify({ data:
      url.includes("/api/models?") ? { items: [model], page: 1, page_size: 20, total: 1 }
        : url.includes("/revisions") ? [] : { initialized: false },
    }))));
    render(<ModelsClient role={role} />);
    expect(await screen.findByText("P22状态")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "设置价格" }) !== null).toBe(role === "admin");
    expect(screen.queryByRole("button", { name: "暂停调用" }) !== null).toBe(role === "admin");
    expect(await screen.findByText("计费处理进度：尚未初始化")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "查看详情" }));
    expect(await screen.findByText("R3")).toBeInTheDocument();
    expect(screen.getByText("R4")).toBeInTheDocument();
    expect(screen.getByText("配置同步中")).toBeInTheDocument();
  });
  it.each([
    ["image", "per_image", "张"], ["video", "per_second", "秒"], ["video", "per_request", "次"],
  ] as const)("calculates %s margin for %s only with valid prices and known cost", (type, pricing_unit, unit) => {
    render(<PricingEditor role="admin" open target={{ ...model, type, pricing_unit, unit_price: "1.25", cost_unit_price: null, effective_revision: undefined }} onOpenChange={vi.fn()} onSaved={vi.fn()} />);
    expect(screen.getByText("待确认")).toBeInTheDocument();
    expect(screen.getByText("单位预计毛利：成本未知")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("单位成本"), { target: { value: "0" } });
    expect(screen.getByText(`单位预计毛利：1.250000 人民币元 / ${unit}`)).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("单位成本"), { target: { value: "1e3" } });
    expect(screen.getByText("单位预计毛利：待填写有效售价和成本")).toBeInTheDocument();
  });
  it("replays exact original request and key after lost response",async()=>{
    const requests:RequestInit[]=[];
    vi.stubGlobal("fetch",vi.fn(async(_url:string,init:RequestInit)=>{
      requests.push(init);
      if(requests.length===1)throw new TypeError("synthetic lost response");
      return new Response(JSON.stringify({data:{...model,configuration_state:"applied"}}));
    }));
    const saved=vi.fn();
    render(<PricingEditor role="admin" open target={model} onOpenChange={vi.fn()} onSaved={saved}/>);
    fireEvent.change(screen.getByLabelText("变更原因"),{target:{value:"验证原请求稳定恢复"}});
    fireEvent.click(screen.getByRole("button",{name:"测试验证"}));
    fireEvent.click(screen.getByRole("button",{name:"保存模型价格"}));
    await screen.findByText("synthetic lost response");
    fireEvent.click(screen.getByRole("button",{name:/保存模型价格|继续同步原修订/}));
    await waitFor(()=>expect(saved).toHaveBeenCalledOnce());
    expect(requests).toHaveLength(2);
    expect(new Headers(requests[0].headers).get("x-idempotency-key")).toBeTruthy();
    expect(new Headers(requests[1].headers).get("x-idempotency-key")).toBe(new Headers(requests[0].headers).get("x-idempotency-key"));
    expect(requests[1].body).toBe(requests[0].body);
    expect(JSON.parse(requests[1].body as string).expected_revision).toBe(4);
  });
  it("keeps original command available while persistent switch is pending",async()=>{
    const requests:RequestInit[]=[];
    vi.stubGlobal("fetch",vi.fn(async(_url:string,init:RequestInit)=>{requests.push(init);return new Response(JSON.stringify({state:"partially_applied",data:{...model,configuration_state:"configuring"}}),{status:202})}));
    const saved=vi.fn();
    render(<PricingEditor role="admin" open target={model} onOpenChange={vi.fn()} onSaved={saved}/>);
    fireEvent.change(screen.getByLabelText("变更原因"),{target:{value:"等待全部映射同步"}});
    fireEvent.click(screen.getByRole("button",{name:"测试验证"}));
    fireEvent.click(screen.getByRole("button",{name:"保存模型价格"}));
    await waitFor(()=>expect(requests).toHaveLength(1));
    expect(await screen.findByRole("button",{name:"继续同步原修订"})).toBeEnabled();
    expect(saved).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button",{name:"继续同步原修订"}));
    await waitFor(()=>expect(requests).toHaveLength(2));
    expect(requests[1]).toEqual(requests[0]);
  });
});
