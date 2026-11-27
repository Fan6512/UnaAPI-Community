import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { UnifiedOnboarding, mergeDiscoveredModels, parseAccountLines, parseSingleAccount, parseModelLines } from "@/components/channels/unified-onboarding";
vi.mock("@/components/step-up-dialog", () => ({ StepUpDialog: ({ onVerified }: { onVerified: () => void }) => <button type="button" onClick={onVerified}>测试验证</button> }));
afterEach(() => { cleanup(); vi.unstubAllGlobals(); });
const first = { id: "a".repeat(32), name: "account-a", provider: "synthetic", default_priority: 17, default_weight: 3 };
const second = { ...first, id: "b".repeat(32), name: "account-b" };
const pricing = { model: "known", type: "text", pricing_unit: "per_token", status: "active", v1_status: "enabled", revision: 2, cost_input_price: "2", cost_output_price: "4", cost_cache_hit_ratio: "1.0000", input_price: "5", output_price: "10" };
const data = (value: unknown) => new Response(JSON.stringify({ data: value }));
function setup({ exists = true, image = false, mappings = [] as unknown[], write = async (_url: string, _init: RequestInit): Promise<Response> => data({ model: "known", configuration_state: "configured_pending_sync" }) } = {}) {
  let created = false;
  const fetcher = vi.fn(async (url: string, init: RequestInit = {}) => {
    if (init.method === "POST") { let response = await write(url, init); if (response.ok && url.includes("/mappings")) { const payload = await response.json(); response = data({ ...payload.data, channel_id: JSON.parse(init.body as string).channel_id }); } if (response.ok && url.endsWith("/models")) created = true; return response; }
    if (url.includes("?status=active")) return data({ items: [first, second], total: 2 });
    if (url.endsWith("/mappings")) return data(url.includes(first.id) ? mappings : []);
    if (image && [first, second].some(account => url.endsWith("/channels/" + account.id))) {
      const account = url.endsWith(first.id) ? first : second;
      return data({ ...account, base_url: "https://" + account.name + ".example/v1", credential: { secret_fingerprint: account.id.repeat(2) } });
    }
    if (image && url.endsWith("/models/other")) return new Response("{}", { status: 404 });
    if (image && url.endsWith("/models/known")) return exists || created
      ? data({ model: "known", type: "image", provider: "synthetic", pricing_unit: "per_image", status: "active", v1_status: "candidate", revision: 7, unit_price: "0.5", cost_unit_price: "0.1", serving: false })
      : new Response("{}", { status: 404 });
    if (url.endsWith("/models/known")) return exists || created ? data({ ...pricing, revision: created ? 7 : 2 }) : new Response("{}", { status: 404 });
    if (url.endsWith(`/${first.id}/models`)) return data(["known"]);
    throw new Error(`Unexpected request ${url}`);
  });
  vi.stubGlobal("fetch", fetcher);
  const onSaved = vi.fn();
  render(<UnifiedOnboarding open onOpenChange={vi.fn()} onSaved={onSaved} />);
  return { fetcher, onSaved, posts: () => fetcher.mock.calls.filter(([, init]) => init?.method === "POST") };
}
function enterBatchAccounts(value: string) {
  const toggle = screen.getByLabelText("高级：批量导入渠道") as HTMLInputElement;
  if (!toggle.checked) fireEvent.click(toggle);
  fireEvent.change(screen.getByLabelText(/账号别名/), { target: { value } });
}
async function fill(two = true) {
  fireEvent.click(screen.getByRole("button", { name: /选择已有活动渠道/ }));
  await screen.findByRole("button", { name: "获取 account-a 模型" });
  fireEvent.click(screen.getByRole("button", { name: "测试验证" }));
  fireEvent.change(screen.getByLabelText("变更原因"), { target: { value: "合成渠道模型配置" } });
  for (const [index, account] of (two ? [first, second] : [first]).entries()) {
    fireEvent.change(screen.getByLabelText(`${account.name} 模型（上游名 | 对外别名，每行一个）`), { target: { value: "known" } });
    if (screen.queryByLabelText(`${account.name} / known 输入成本`)) {
      for (const [label, value] of [["输入成本", String(2 * (index + 1))], ["输出成本", String(4 * (index + 1))], ["账户成本资料来源（勿填密钥）", "账号合同2026"]]) fireEvent.change(screen.getByLabelText(`${account.name} / known ${label}`), { target: { value } });
      fireEvent.click(screen.getByLabelText(new RegExp(`${account.name} / known 已核对`)));
    }
  }
}
async function preview() {
  fireEvent.click(screen.getByRole("button", { name: "预览模型价格与映射" }));
  await screen.findByText("确认本次预览（不含 Key 明文）");
}
async function apply() { fireEvent.click(screen.getByRole("button", { name: "确认并提交当前批次" })); }
describe("independent account onboarding", () => {
  it("defaults to a single Key and keeps model contracts out of the channel connection step", async () => {
    const fetcher = vi.fn().mockResolvedValue(data({ preview_hash: "f".repeat(64), items: [{ name: "single" }] }));
    vi.stubGlobal("fetch", fetcher);
    render(<UnifiedOnboarding open onOpenChange={vi.fn()} onSaved={vi.fn()} />);
    expect(screen.queryByLabelText(/账号别名/)).not.toBeInTheDocument();
    expect(screen.queryByLabelText("图片售价（人民币元 / 张）")).not.toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("渠道名称"), { target: { value: "single" } });
    fireEvent.change(screen.getByLabelText("API Key"), { target: { value: "synthetic-single-credential" } });
    fireEvent.change(screen.getByLabelText("API 根地址"), { target: { value: "https://example.com" } });
    fireEvent.change(screen.getByLabelText("变更原因"), { target: { value: "添加测试渠道" } });
    fireEvent.click(screen.getByRole("button", { name: "测试验证" }));
    fireEvent.click(screen.getByRole("button", { name: "预览批量渠道" }));
    await screen.findByText("确认本次预览（不含 Key 明文）");
    const payload = JSON.parse(String(fetcher.mock.calls[0][1].body));
    expect(payload.items).toHaveLength(1);
    expect(payload.items[0]).toMatchObject({ credential: "synthetic-single-credential", channel: { name: "single", provider: "openai" } });
    expect(document.body.innerHTML).not.toContain("synthetic-single-credential");
  });
  it("channel management keeps pricing off the page even after a successful single-Key save", async () => {
    const created = { ...first, name: "solo", provider: "openai" };
    const fetcher = vi.fn()
      .mockResolvedValueOnce(data({ preview_hash: "f".repeat(64), items: [{ name: "solo" }] }))
      .mockResolvedValueOnce(data({ items: [{ item_id: "account-1", status: "applied", channel: created }] }))
      .mockResolvedValueOnce(data(["test-model"]));
    vi.stubGlobal("fetch", fetcher);
    const onSaved = vi.fn();
    const onOpenChange = vi.fn();
    render(<UnifiedOnboarding open channelOnly onOpenChange={onOpenChange} onSaved={onSaved} />);
    expect(screen.queryByLabelText("模型类型")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("图片售价（人民币元 / 张）")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("变更原因")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "选择已有活动渠道" })).not.toBeInTheDocument();
    expect(screen.getByLabelText("API Key")).toHaveAttribute("type", "password");
    fireEvent.change(screen.getByLabelText("渠道名称"), { target: { value: "solo" } });
    fireEvent.change(screen.getByLabelText("API Key"), { target: { value: "synthetic-secret-for-test" } });
    fireEvent.change(screen.getByLabelText("API 根地址"), { target: { value: "https://example.com" } });
    fireEvent.click(screen.getByRole("button", { name: "测试验证" }));
    fireEvent.click(screen.getByRole("button", { name: "保存并检查连接" }));
    await waitFor(() => expect(onSaved).toHaveBeenCalledWith(expect.stringContaining("可读取上游模型列表")));
    expect(onOpenChange).toHaveBeenCalledWith(false);
    const submitted = JSON.parse(String(fetcher.mock.calls[0][1].body));
    expect(submitted).toMatchObject({ reason: "新增渠道", items: [{ channel: { name: "solo", provider: "openai" } }] });
    expect(document.body.innerHTML).not.toContain("synthetic-secret-for-test");
    expect(fetcher).toHaveBeenCalledTimes(3);
    expect(fetcher.mock.calls[2][0]).toBe(`/admin/api/channels/${created.id}/models`);
    expect(screen.queryByLabelText("模型类型")).not.toBeInTheDocument();
    expect(screen.getByLabelText("API Key")).toHaveValue("");
    expect(document.body.innerHTML).not.toContain("synthetic-secret-for-test");
  });
  it("one-click channel save retries its original idempotency key after a lost apply response", async () => {
    const created = { ...first, name: "retry-one", provider: "openai" };
    const fetcher = vi.fn()
      .mockResolvedValueOnce(data({ preview_hash: "f".repeat(64), items: [{ name: "retry-one" }] }))
      .mockRejectedValueOnce(new TypeError("synthetic network lost"))
      .mockResolvedValueOnce(data({ items: [{ item_id: "account-1", status: "applied", channel: created }] }))
      .mockResolvedValueOnce(data(["test-model"]));
    vi.stubGlobal("fetch", fetcher);
    const onSaved = vi.fn();
    render(<UnifiedOnboarding open channelOnly onOpenChange={vi.fn()} onSaved={onSaved} />);
    fireEvent.change(screen.getByLabelText("渠道名称"), { target: { value: "retry-one" } });
    fireEvent.change(screen.getByLabelText("API Key"), { target: { value: "synthetic-retry-secret" } });
    fireEvent.change(screen.getByLabelText("API 根地址"), { target: { value: "https://example.com" } });
    fireEvent.click(screen.getByRole("button", { name: "测试验证" }));
    fireEvent.click(screen.getByRole("button", { name: "保存并检查连接" }));
    await screen.findByText("synthetic network lost");
    expect(screen.getByRole("button", { name: "使用原请求重试保存" })).toBeEnabled();
    expect(screen.queryByRole("button", { name: "保存并检查连接" })).toBeNull();
    expect(onSaved).not.toHaveBeenCalled();
    expect(document.body.innerHTML).not.toContain("synthetic-retry-secret");
    fireEvent.click(screen.getByRole("button", { name: "使用原请求重试保存" }));
    await waitFor(() => expect(onSaved).toHaveBeenCalledOnce());
    const firstApply = fetcher.mock.calls[1][1], replay = fetcher.mock.calls[2][1];
    expect(firstApply.body).toBe(replay.body);
    expect(new Headers(firstApply.headers).get("x-idempotency-key")).toBe(new Headers(replay.headers).get("x-idempotency-key"));
    expect(fetcher).toHaveBeenCalledTimes(4);
  });
  it("a failed channel apply can be exited after explicit duplicate-risk confirmation", async () => {
    const fetcher = vi.fn()
      .mockResolvedValueOnce(data({ preview_hash: "f".repeat(64), items: [{ name: "unauthorized" }] }))
      .mockResolvedValueOnce(new Response(JSON.stringify({ code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" }), { status: 401 }));
    vi.stubGlobal("fetch", fetcher);
    const confirm = vi.fn().mockReturnValueOnce(false).mockReturnValueOnce(true);
    vi.stubGlobal("confirm", confirm);
    const onOpenChange = vi.fn();
    render(<UnifiedOnboarding open channelOnly onOpenChange={onOpenChange} onSaved={vi.fn()} />);
    fireEvent.change(screen.getByLabelText("渠道名称"), { target: { value: "unauthorized" } });
    fireEvent.change(screen.getByLabelText("API Key"), { target: { value: "synthetic-key" } });
    fireEvent.change(screen.getByLabelText("API 根地址"), { target: { value: "https://example.com" } });
    fireEvent.click(screen.getByRole("button", { name: "测试验证" }));
    fireEvent.click(screen.getByRole("button", { name: "保存并检查连接" }));
    await screen.findByText("管理会话已失效");
    expect(screen.getByRole("button", { name: "退出并核对" })).toBeEnabled();
    expect(screen.queryByRole("button", { name: "保存并检查连接" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "退出并核对" }));
    expect(onOpenChange).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "退出并核对" }));
    expect(onOpenChange).toHaveBeenCalledWith(false);
    expect(confirm).toHaveBeenCalledTimes(2);
    expect(fetcher).toHaveBeenCalledTimes(2);
  });

  it.each([
    ["permission denied", 502, "CHANNEL_MODEL_DISCOVERY_DENIED", "上游拒绝访问模型列表，请检查 API Key 及其列表权限"],
    ["list unavailable", 422, "CHANNEL_MODEL_DISCOVERY_UNAVAILABLE", "模型列表不可用，可手动填写供应商模型 ID"],
    ["invalid upstream response", 502, "CHANNEL_MODEL_DISCOVERY_INVALID_RESPONSE", "上游模型列表响应异常，请检查 API 地址或稍后重试"],
    ["fetch failure", new TypeError("Failed to fetch"), "", "读取上游模型列表失败，请在渠道列表重试检查。"],
    ["interrupted request", new DOMException("Network request aborted", "AbortError"), "", "读取上游模型列表失败，请在渠道列表重试检查。"],
  ])("a saved channel reports a discovery failure (%s) without repeating the POST", async (_scenario, result, code, message) => {
    const created = { ...first, name: "bad-key", provider: "openai" };
    const fetcher = vi.fn()
      .mockResolvedValueOnce(data({ preview_hash: "f".repeat(64), items: [{ name: "bad-key" }] }))
      .mockResolvedValueOnce(data({ items: [{ item_id: "account-1", status: "applied", channel: created }] }))
      .mockImplementationOnce(async () => {
        if (typeof result !== "number") throw result;
        return new Response(JSON.stringify({ code, message }), { status: result });
      });
    vi.stubGlobal("fetch", fetcher);
    const onSaved = vi.fn();
    const onOpenChange = vi.fn();
    render(<UnifiedOnboarding open channelOnly onOpenChange={onOpenChange} onSaved={onSaved} />);
    fireEvent.change(screen.getByLabelText("渠道名称"), { target: { value: "bad-key" } });
    fireEvent.change(screen.getByLabelText("API Key"), { target: { value: "synthetic-bad-key" } });
    fireEvent.change(screen.getByLabelText("API 根地址"), { target: { value: "https://example.com" } });
    fireEvent.click(screen.getByRole("button", { name: "测试验证" }));
    fireEvent.click(screen.getByRole("button", { name: "保存并检查连接" }));
    await waitFor(() => expect(onSaved).toHaveBeenCalledWith(`渠道「${created.name}」已保存。${message}`));
    expect(onOpenChange).toHaveBeenCalledWith(false);
    expect(onSaved).toHaveBeenCalledTimes(1);
    expect(fetcher.mock.calls.map(([, init]) => init?.method)).toEqual(["POST", "POST", "GET"]);
    expect(document.body.innerHTML).not.toContain("synthetic-bad-key");
  });
  it("model-only entry selects an existing channel without any Key field or extra channel creation", async () => {
    const fetcher = vi.fn()
      .mockResolvedValueOnce(data({ items: [first], total: 1 }))
      .mockResolvedValueOnce(data([]))
      .mockResolvedValueOnce(data(["known", "another"]));
    vi.stubGlobal("fetch", fetcher);
    render(<UnifiedOnboarding open modelOnly onOpenChange={vi.fn()} onSaved={vi.fn()} />);
    expect(screen.getByRole("dialog", { name: "添加模型" })).toBeInTheDocument();
    expect(screen.queryByLabelText("API Key")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("渠道名称")).not.toBeInTheDocument();
    await screen.findByRole("option", { name: "account-a · synthetic" });
    fireEvent.change(screen.getByLabelText("选择已有渠道"), { target: { value: first.id } });
    fireEvent.click(await screen.findByRole("button", { name: "获取 account-a 模型" }));
    const search = await screen.findByLabelText("搜索上游模型");
    fireEvent.change(search, { target: { value: "known" } });
    expect(screen.queryByRole("checkbox", { name: "another" })).toBeNull();
    fireEvent.click(screen.getByRole("checkbox", { name: "known" }));
    fireEvent.change(search, { target: { value: "" } });
    fireEvent.click(screen.getByRole("checkbox", { name: "another" }));
    expect(screen.getByLabelText(/account-a 的模型 ID/)).toHaveValue("known\nanother");
    expect(fetcher).toHaveBeenCalledTimes(3);
    expect(fetcher.mock.calls.every(([, init]) => !init || init.method !== "POST")).toBe(true);
  });
  it("accepts a plain single Key without an account delimiter", () => {
    expect(parseSingleAccount(" Orbelis ", " synthetic-key ")).toEqual([{ item_id: "account-1", name: "Orbelis", credential: "synthetic-key" }]);
    expect(() => parseSingleAccount("", "synthetic-key")).toThrow("请填写渠道名称");
    expect(() => parseSingleAccount("Orbelis", "")).toThrow();
  });
  it('shows image unit, explicit size and zero rules, and negative margin without adding a veto',async()=>{
    setup();await fill(false);fireEvent.change(screen.getByLabelText('模型类型'),{target:{value:'image'}});
    expect(screen.getByText('固定按实际最终输出张数计费')).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText('图片售价（人民币元 / 张）'),{target:{value:'0.1'}});
    fireEvent.change(screen.getByLabelText('account-a / known 采购成本（人民币元 / 张）'),{target:{value:'0.2'}});
    expect(screen.getByRole('alert')).toHaveTextContent('负毛利');
    expect(screen.getByText(/零输出及不确定费用保留待核对/)).toBeInTheDocument();
    expect(screen.getByRole('button',{name:'预览图片价格与映射'})).toBeEnabled();
  });
  it("keeps Chat image onboarding planned and directs confirmation to the dedicated review", async () => {
    const { posts, onSaved } = setup({
      image: true, exists: false,
      write: async (_url, init) => data({ model: JSON.parse(String(init.body)).model, serving: false }),
    });
    await fill(false);
    fireEvent.change(screen.getByLabelText("模型类型"), { target: { value: "image" } });
    const row = within(screen.getByRole("group", { name: "account-a / known" }));
    const change = (label: string, value: string) => fireEvent.change(row.getByLabelText(label), { target: { value } });
    change("请求协议", "openai_images");
    expect(row.queryByLabelText("负责人已确认该模型与渠道的收费合同")).not.toBeInTheDocument();
    change("请求协议", "openai_chat_images");
    expect(row.getByLabelText("尺寸规则")).toHaveValue("provider_default");
    expect(row.getByLabelText("尺寸规则")).toBeDisabled();
    expect(row.queryByLabelText("负责人已确认该模型与渠道的收费合同")).not.toBeInTheDocument();
    expect(row.queryByLabelText("合同明确完整响应零输出不收费")).not.toBeInTheDocument();
    expect(row.getByText(/合同须通过独立的「审核图片合同」/)).toBeInTheDocument();
    change("account-a / known 采购成本（人民币元 / 张）", "0.1");
    change("account-a / known 账户采购资料来源", "synthetic account terms");
    change("图片售价（人民币元 / 张）", "0.5");
    fireEvent.click(row.getByLabelText("已确认该独立账号的模型、协议和采购口径"));
    fireEvent.click(screen.getByRole("button", { name: "预览图片价格与映射" }));
    await screen.findByText("确认本次预览（不含 Key 明文）");
    expect(posts()).toHaveLength(0);
    await apply();
    await waitFor(() => expect(onSaved).toHaveBeenCalledOnce());
    expect(posts()).toHaveLength(1);
    expect(JSON.parse(String(posts()[0][1]?.body))).toMatchObject({
      model: "known", verification_evidence: {
        image_contract: { state: "planned", zero_output_rule: "hold" },
        image_capabilities: { request_profile: "openai_chat_images", size_mode: "provider_default", default_size: null, max_n: 1, streaming: false },
      },
    });
  });

  it("previews all image declarations before writes and freezes independent channel/model evidence", async () => {
    const { posts, onSaved } = setup({
      image: true, exists: false,
      write: async (_url, init) => data({ model: JSON.parse(String(init.body)).model, serving: false }),
    });
    await fill();
    fireEvent.change(screen.getByLabelText("模型类型"), { target: { value: "image" } });
    fireEvent.change(screen.getByLabelText("account-a 模型（上游名 | 对外别名，每行一个）"), { target: { value: "up-a | known\nother" } });
    fireEvent.change(screen.getByLabelText("account-b 模型（上游名 | 对外别名，每行一个）"), { target: { value: "up-b | known" } });

    const configure = (account: string, model: string, profile: string, mode: string, cost: string) => {
      const row = within(screen.getByRole("group", { name: account + " / " + model }));
      const change = (label: string, value: string) => fireEvent.change(row.getByLabelText(label), { target: { value } });
      change("请求协议", profile);
      change("尺寸规则", mode);
      change(account + " / " + model + " 采购成本（人民币元 / 张）", cost);
      change(account + " / " + model + " 账户采购资料来源", account + " price sheet");
      fireEvent.click(row.getByLabelText("已确认该独立账号的模型、协议和采购口径"));
      return { row, change };
    };

    const a = configure("account-a", "known", "openai_images", "choices", "0.1");
    a.change("图片售价（人民币元 / 张）", "0.5");
    a.change("默认尺寸", "1024x1024");
    a.change("允许尺寸", "1024x1024, 1024x1536");
    a.change("质量选项", "standard, hd");
    a.change("画风选项", "natural");
    a.change("输出格式", "png");
    a.change("供应商能力规则来源（勿含密钥）", "account-a model specification");
    fireEvent.click(a.row.getByLabelText("已核对模型能力资料"));
    a.change("收费规则来源（勿含密钥）", "account-a terms");
    a.change("合同版本", "rev-a");
    a.change("合同生效时间", "2026-01-01T00:00");
    fireEvent.click(a.row.getByLabelText(/同一单张价采购/));
    a.change("质量选项", "standard, hd, draft");
    expect(a.row.getByLabelText(/同一单张价采购/)).not.toBeChecked();
    expect(a.row.queryByLabelText("负责人已确认该模型与渠道的收费合同")).not.toBeInTheDocument();
    a.change("质量选项", "standard, hd");
    fireEvent.click(a.row.getByLabelText("已核对模型能力资料"));
    fireEvent.click(a.row.getByLabelText(/同一单张价采购/));

    const other = configure("account-a", "other", "siliconflow_images", "provider_default", "0.3");
    other.change("图片售价（人民币元 / 张）", "0.7");
    expect(other.row.getByLabelText(/同一单张价采购/)).not.toBeChecked();
    const b = configure("account-b", "known", "ark_images", "tiers", "0.2");
    expect(b.row.getByLabelText(/同一单张价采购/)).not.toBeChecked();
    expect(b.row.getByLabelText("图片售价（人民币元 / 张）")).toHaveValue("0.5");
    b.change("默认尺寸", "2K");
    b.change("允许档位", "2K, 2K");
    fireEvent.click(screen.getByRole("button", { name: "预览图片价格与映射" }));
    await screen.findByText(/account-b \/ known 图片能力或合同无效.*重复/);
    expect(posts()).toHaveLength(0);
    expect(screen.queryByText("确认本次预览（不含 Key 明文）")).not.toBeInTheDocument();

    b.change("允许档位", "2K, 4K");
    fireEvent.click(screen.getByRole("button", { name: "预览图片价格与映射" }));
    await screen.findByText("确认本次预览（不含 Key 明文）");
    expect(screen.getAllByText(/其它渠道能力不同或未声明/)).toHaveLength(2);
    expect(posts()).toHaveLength(0);
    await apply();
    await waitFor(() => expect(onSaved).toHaveBeenCalledOnce());

    const bodies = posts().map(([, init]) => JSON.parse(String(init?.body)));
    expect(bodies).toHaveLength(3);
    expect(bodies[0]).toMatchObject({ model: "known", unit_price: "0.5", verification_evidence: {
      image_contract: { channel_id: first.id, upstream_model: "up-a", state: "planned", all_allowed_sizes_confirmed: true, zero_output_rule: "hold" },
      image_capabilities: { request_profile: "openai_images", allowed_sizes: ["1024x1024", "1024x1536"], quality_values: ["standard", "hd"], style_values: ["natural"], output_formats: ["png"], max_n: 1, streaming: false },
    } });
    expect(bodies[1]).toMatchObject({ model: "other", unit_price: "0.7", verification_evidence: {
      image_contract: { channel_id: first.id, state: "planned", all_allowed_sizes_confirmed: false },
      image_capabilities: { request_profile: "siliconflow_images", default_size: null },
    } });
    expect(screen.getAllByText(/价格配置：已保存.*固定价合同：待确认.*未提交镜像/)).toHaveLength(3);
    expect(screen.getAllByText(/候选已保存，当前不可调用。请在渠道模型映射列表选择「审核图片合同」/)).toHaveLength(3);
    expect(screen.queryByText(/价格配置：已保存.*固定价合同：已确认/)).not.toBeInTheDocument();
    expect(bodies[2]).toMatchObject({ model: "known", cost_ratio: "2.0000", status: "disabled", verification_evidence: {
      pricing_revision: 7, image_contract: { channel_id: second.id, upstream_model: "up-b", state: "planned", all_allowed_sizes_confirmed: false },
      image_capabilities: { request_profile: "ark_images", allowed_sizes: ["2K", "4K"], default_size: "2K", max_n: 1, streaming: false },
    } });
  });

  it("reuses public prices, derives distinct exact costs and native existing routing", async () => {
    const { posts, onSaved } = setup({ mappings: [{ model: "other", priority: 9, weight: 5 }] });
    await fill(); await preview(); await apply();
    await waitFor(() => expect(onSaved).toHaveBeenCalledOnce());
    expect(posts()).toHaveLength(2);
    expect(posts().map(([url]) => url)).toEqual([`/admin/api/channels/${first.id}/mappings`, `/admin/api/channels/${second.id}/mappings`]);
    expect(JSON.parse(posts()[0][1]!.body as string)).toMatchObject({ model: "known", cost_ratio: "1.0000", priority: 9, weight: 5, verification_evidence: { pricing_revision: 2, compatibility_confirmed: true } });
    expect(JSON.parse(posts()[1][1]!.body as string)).toMatchObject({ cost_ratio: "2.0000", priority: 17, weight: 3 });
    expect(JSON.parse(posts()[0][1]!.body as string)).not.toHaveProperty("input_price");
  });
  it("creates shared public model once with first mapping then binds persisted revision", async () => {
    const { posts, onSaved } = setup({ exists: false });
    await fill();
    for (const [label, value] of [["输入售价", "5"], ["输出售价", "10"], ["上下文长度", "32768"]]) fireEvent.change(screen.getByLabelText(label), { target: { value } });
    await preview(); await apply();
    await waitFor(() => expect(onSaved).toHaveBeenCalledOnce());
    expect(posts()).toHaveLength(2);
    expect(posts()[0][0]).toBe("/admin/api/models");
    expect(JSON.parse(posts()[0][1]!.body as string)).toMatchObject({ channel_id: first.id, cache_hit_ratio: "1.0000", cost_cache_hit_ratio: "1.0000", cost_input_price: "2", supports_vision: false, supports_streaming: false });
    expect(JSON.parse(posts()[1][1]!.body as string)).toMatchObject({ channel_id: second.id, cost_ratio: "2.0000", verification_evidence: { pricing_revision: 7 } });
  });
  it("rejects incompatible input/output costs before any write", async () => {
    const { posts } = setup(); await fill();
    fireEvent.change(screen.getByLabelText("account-b / known 输出成本"), { target: { value: "9" } });
    fireEvent.click(screen.getByRole("button", { name: "预览模型价格与映射" }));
    await screen.findByText(/采购成本无法使用同一精确倍率表达/);
    expect(posts()).toHaveLength(0);
  });
  it("stops dependent mapping on unknown pricing GET, then retries after a valid revision read", async () => {
    const { fetcher, posts, onSaved } = setup({ exists: false });
    await fill();
    for (const [label, value] of [["输入售价", "5"], ["输出售价", "10"], ["上下文长度", "32768"]]) fireEvent.change(screen.getByLabelText(label), { target: { value } });
    await preview();
    const original = fetcher.getMockImplementation()!;
    let unknown = true;
    fetcher.mockImplementation(async (url, init = {}) => init.method !== "POST" && url.endsWith("/models/known") && unknown ? data({}) : original(url, init));
    await apply();
    await screen.findByText(/新模型价格版本未知/);
    expect(posts()).toHaveLength(1);
    unknown = false;
    const retry = screen.getByRole("button", { name: "使用原请求与幂等键重试" });
    await waitFor(() => expect(retry).toBeEnabled()); fireEvent.click(retry);
    await waitFor(() => expect(onSaved).toHaveBeenCalledOnce());
    expect(posts()).toHaveLength(2);
    expect(posts().filter(([url]) => url.endsWith("/models"))).toHaveLength(1);
  });
  it("preserves already mapped models without requesting cost edits or writes", async () => {
    const { posts } = setup({ mappings: [{ model: "known", priority: 7, weight: 1 }] });
    await fill(false); await preview();
    expect(screen.getByRole("button", { name: "确认并提交当前批次" })).toBeDisabled();
    expect(posts()).toHaveLength(0);
    expect(screen.getByText(/已有映射，保留；/)).toBeInTheDocument();
  });
  it("preserves legacy DeepSeek mapping without fetching its inactive null-cost price while adding a valid mapping", async () => {
    const legacy = "deepseek-legacy";
    const { fetcher, posts, onSaved } = setup({ mappings: [{ model: legacy, priority: 7, weight: 1 }] });
    const original = fetcher.getMockImplementation()!;
    fetcher.mockImplementation(async (url, init = {}) => url.endsWith(`/models/${legacy}`) ? data({ ...pricing, model: legacy, status: "deprecated", v1_status: "blocked_by_poc", cost_input_price: null, cost_output_price: null }) : original(url, init));
    await fill();
    fireEvent.change(screen.getByLabelText("account-a 模型（上游名 | 对外别名，每行一个）"), { target: { value: legacy } });
    await preview(); await apply();
    await waitFor(() => expect(onSaved).toHaveBeenCalledOnce());
    expect(fetcher.mock.calls.some(([url]) => url.endsWith(`/models/${legacy}`))).toBe(false);
    expect(posts()).toHaveLength(1);
    expect(posts()[0][0]).toBe(`/admin/api/channels/${second.id}/mappings`);
    expect(JSON.parse(posts()[0][1]!.body as string)).toMatchObject({ model: "known", channel_id: second.id, cost_ratio: "2.0000" });
    expect(posts().every(([, init]) => !String(init!.body).includes(legacy))).toBe(true);
    expect(screen.getByText(/已有映射，保留；/)).toBeInTheDocument();
  });
  it("still rejects adding the same legacy DeepSeek model to another channel", async () => {
    const legacy = "deepseek-legacy";
    const { fetcher, posts } = setup({ mappings: [{ model: legacy, priority: 7, weight: 1 }] });
    const original = fetcher.getMockImplementation()!;
    fetcher.mockImplementation(async (url, init = {}) => url.endsWith(`/models/${legacy}`) ? data({ ...pricing, model: legacy, status: "deprecated", v1_status: "blocked_by_poc", cost_input_price: null, cost_output_price: null }) : original(url, init));
    await fill();
    for (const account of [first, second]) fireEvent.change(screen.getByLabelText(`${account.name} 模型（上游名 | 对外别名，每行一个）`), { target: { value: legacy } });
    for (const [label, value] of [["输入成本", "2"], ["输出成本", "4"], ["账户成本资料来源（勿填密钥）", "账号合同2026"]]) fireEvent.change(screen.getByLabelText(`account-b / ${legacy} ${label}`), { target: { value } });
    fireEvent.click(screen.getByLabelText(new RegExp(`account-b / ${legacy} 已核对`)));
    fireEvent.click(screen.getByRole("button", { name: "预览模型价格与映射" }));
    await screen.findByText(/deepseek-legacy 价格未知或含缓存折扣/);
    expect(fetcher.mock.calls.filter(([url]) => url.endsWith(`/models/${legacy}`))).toHaveLength(1);
    expect(posts()).toHaveLength(0);
    expect(screen.queryByText("确认本次预览（不含 Key 明文）")).not.toBeInTheDocument();
  });
  it("freezes unknown mapping body and key, skips previously completed writes", async () => {
    let writes = 0;
    const { posts, onSaved } = setup({ write: async () => { if (++writes === 2) throw new Error("unknown timeout"); return data({ model: "known", configuration_state: "configured_pending_sync" }); } });
    await fill(); await preview(); await apply();
    await screen.findByText("unknown timeout");
    const retry = screen.getByRole("button", { name: "使用原请求与幂等键重试" });
    await waitFor(() => expect(retry).toBeEnabled()); fireEvent.click(retry);
    await waitFor(() => expect(onSaved).toHaveBeenCalledOnce());
    expect(posts()).toHaveLength(3);
    expect(posts()[1][1]!.body).toBe(posts()[2][1]!.body);
    expect(posts()[1][1]!.headers).toEqual(posts()[2][1]!.headers);
    expect(posts()[0][0]).not.toBe(posts()[2][0]);
  });
  it("recovers known rejection without forgetting completed rows", async () => {
    let writes = 0;
    setup({ write: async () => ++writes === 2 ? new Response(JSON.stringify({ code: "PRICING_REVISION_CONFLICT", message: "价格变化" }), { status: 409 }) : data({ model: "known" }) });
    await fill(); await preview(); await apply();
    fireEvent.click(await screen.findByRole("button", { name: "重新检查未保存项目" }));
    expect(screen.getByLabelText("account-a 模型（上游名 | 对外别名，每行一个）")).toHaveValue("");
    expect(screen.getByLabelText("account-b 模型（上游名 | 对外别名，每行一个）")).toHaveValue("known | known");
    expect(screen.getByRole("status")).toHaveTextContent(first.id);
  });
  it("discovers for only selected account and retains manual aliases", async () => {
    const { fetcher } = setup();
    fireEvent.click(screen.getByRole("button", { name: /选择已有活动渠道/ }));
    fireEvent.click(await screen.findByRole("button", { name: "获取 account-a 模型" }));
    await waitFor(() => expect(screen.getByLabelText("account-a 模型（上游名 | 对外别名，每行一个）")).toHaveValue("known"));
    expect(screen.getByLabelText("account-b 模型（上游名 | 对外别名，每行一个）")).toHaveValue("");
    expect(fetcher.mock.calls.some(([url]) => url.endsWith(`/${second.id}/models`))).toBe(false);
    expect(mergeDiscoveredModels("upstream-a | manually-named\nold-model", ["upstream-a", "new-model", "new-model"])).toBe("upstream-a | manually-named\nold-model\nnew-model");
  });
  it("hides secrets during preview, freezes batch retry, clears completed batch", async () => {
    const fetcher = vi.fn().mockResolvedValueOnce(data({ preview_hash: "f".repeat(64), items: [{ name: "account-a", credential_fingerprint: "0".repeat(64) }] })).mockRejectedValueOnce(new Error("unknown timeout")).mockResolvedValueOnce(data({ items: [{ item_id: "account-1", status: "applied", channel: first }] }));
    vi.stubGlobal("fetch", fetcher);
    render(<UnifiedOnboarding open onOpenChange={vi.fn()} onSaved={vi.fn()} />);
    for (const [label, value] of [["服务商逻辑分组", "synthetic"], ["API 根地址", "https://example.com"], ["变更原因", "合成账号导入"]]) fireEvent.change(screen.getByLabelText(label), { target: { value } });
    enterBatchAccounts("account-a | synthetic-only-secret");
    fireEvent.click(screen.getByRole("button", { name: "测试验证" }));
    fireEvent.click(screen.getByRole("button", { name: "预览批量渠道" }));
    await screen.findByText("确认本次预览（不含 Key 明文）");
    expect(screen.queryByLabelText(/账号别名/)).not.toBeInTheDocument();
    expect(document.body.innerHTML).not.toContain("synthetic-only-secret");
    await apply(); await screen.findByText("unknown timeout");
    const retry = screen.getByRole("button", { name: "使用原请求与幂等键重试" });
    await waitFor(() => expect(retry).toBeEnabled()); fireEvent.click(retry);
    await waitFor(() => expect(screen.getByLabelText(/账号别名/)).toHaveValue(""));
    expect(fetcher.mock.calls[1][1].body).toBe(fetcher.mock.calls[2][1].body);
    expect(fetcher.mock.calls[1][1].headers).toEqual(fetcher.mock.calls[2][1].headers);
    expect(localStorage.length).toBe(0);
  });
  it("does not clear frozen channel batch when result cardinality is ambiguous", async () => {
    const fetcher = vi.fn().mockResolvedValueOnce(data({ preview_hash: "f".repeat(64), items: [{ name: "account-a" }] })).mockResolvedValueOnce(data({ items: [] }));
    vi.stubGlobal("fetch", fetcher);
    render(<UnifiedOnboarding open onOpenChange={vi.fn()} onSaved={vi.fn()} />);
    for (const [label, value] of [["服务商逻辑分组", "synthetic"], ["API 根地址", "https://example.com"], ["变更原因", "合成账号导入"]]) fireEvent.change(screen.getByLabelText(label), { target: { value } });
    enterBatchAccounts("account-a | synthetic-only-secret");
    fireEvent.click(screen.getByRole("button", { name: "测试验证" }));
    fireEvent.click(screen.getByRole("button", { name: "预览批量渠道" }));
    await screen.findByText("确认本次预览（不含 Key 明文）"); await apply();
    await screen.findByText(/批量结果未知/);
    expect(screen.getByRole("button", { name: "使用原请求与幂等键重试" })).toBeInTheDocument();
    expect(screen.queryByLabelText(/账号别名/)).not.toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "关闭" }).find(button => button.textContent === "关闭")).toBeDisabled();
  });
  it("corrects known failed channels only and retains successful channel identities", async () => {
    const fixed = { ...second, name: "account-b-fixed" };
    const fetcher = vi.fn()
      .mockResolvedValueOnce(data({ preview_hash: "f".repeat(64), items: [{ name: first.name }, { name: second.name }] }))
      .mockResolvedValueOnce(data({ items: [{ item_id: "account-1", status: "applied", channel: first }, { item_id: "account-2", status: "failed", code: "CHANNEL_CONFLICT" }] }))
      .mockResolvedValueOnce(data({ preview_hash: "e".repeat(64), items: [{ name: fixed.name }] }))
      .mockResolvedValueOnce(data({ items: [{ item_id: "account-1", status: "applied", channel: fixed }] }));
    vi.stubGlobal("fetch", fetcher);
    const onSaved = vi.fn(); render(<UnifiedOnboarding open onOpenChange={vi.fn()} onSaved={onSaved} />);
    for (const [label, value] of [["服务商逻辑分组", "synthetic"], ["API 根地址", "https://example.com"], ["变更原因", "合成账号导入"]]) fireEvent.change(screen.getByLabelText(label), { target: { value } });
    enterBatchAccounts("account-a | secret-a\naccount-b | secret-b");
    fireEvent.click(screen.getByRole("button", { name: "测试验证" }));
    fireEvent.click(screen.getByRole("button", { name: "预览批量渠道" }));
    await screen.findByText("确认本次预览（不含 Key 明文）"); await apply();
    const recover = await screen.findByRole("button", { name: "重新检查失败渠道" });
    await waitFor(() => expect(recover).toBeEnabled()); fireEvent.click(recover);
    expect(screen.getByLabelText(/账号别名/)).toHaveValue("account-b | secret-b");
    expect(screen.getByRole("status")).toHaveTextContent(first.id);
    expect(screen.getByRole("button", { name: "获取 account-a 模型" })).toBeInTheDocument();
    enterBatchAccounts("account-b-fixed | secret-b");
    fireEvent.click(screen.getByRole("button", { name: "预览批量渠道" }));
    await screen.findByText("确认本次预览（不含 Key 明文）"); await apply();
    await waitFor(() => expect(onSaved).toHaveBeenCalledOnce());
    const retried = JSON.parse(fetcher.mock.calls[3][1].body);
    expect(retried.items).toHaveLength(1);
    expect(retried.items[0]).toMatchObject({ credential: "secret-b", channel: { name: "account-b-fixed" } });
    expect(fetcher.mock.calls[3][1].body).not.toContain("secret-a");
    expect(fetcher.mock.calls[1][1].headers["x-idempotency-key"]).not.toBe(fetcher.mock.calls[3][1].headers["x-idempotency-key"]);
    expect(screen.getByRole("button", { name: "获取 account-a 模型" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "获取 account-b-fixed 模型" })).toBeInTheDocument();
  });
  it.each(["INTERNAL_ERROR", undefined])("keeps unknown channel failure %s frozen", async code => {
    const fetcher = vi.fn().mockResolvedValueOnce(data({ preview_hash: "f".repeat(64), items: [{ name: first.name }] })).mockResolvedValueOnce(data({ items: [{ item_id: "account-1", status: "failed", code }] }));
    vi.stubGlobal("fetch", fetcher);
    render(<UnifiedOnboarding open onOpenChange={vi.fn()} onSaved={vi.fn()} />);
    for (const [label, value] of [["服务商逻辑分组", "synthetic"], ["API 根地址", "https://example.com"], ["变更原因", "合成账号导入"]]) fireEvent.change(screen.getByLabelText(label), { target: { value } });
    enterBatchAccounts("account-a | secret-a");
    fireEvent.click(screen.getByRole("button", { name: "测试验证" }));
    fireEvent.click(screen.getByRole("button", { name: "预览批量渠道" }));
    await screen.findByText("确认本次预览（不含 Key 明文）"); await apply();
    await screen.findByText(/部分项目失败/);
    expect(screen.queryByRole("button", { name: "重新检查失败渠道" })).not.toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "关闭" }).find(button => button.textContent === "关闭")).toBeDisabled();
    expect(screen.queryByLabelText(/账号别名/)).not.toBeInTheDocument();
  });
  it("rejects duplicate, ambiguous and oversized account/model imports", () => {
    expect(parseAccountLines("one | synthetic-one\ntwo | synthetic-two")).toHaveLength(2);
    expect(() => parseAccountLines("one | a\nONE | b")).toThrow();
    expect(() => parseAccountLines("one | a | b")).toThrow();
    expect(() => parseAccountLines(Array(101).fill("one | a").join("\n"))).toThrow();
    expect(parseModelLines("text-a")).toEqual([{ model: "text-a", upstream_model: "text-a" }]);
    expect(() => parseModelLines("a | same\nb | same")).toThrow();
  });
});

describe("U2 unified contracts", () => {
  it("saves one manually entered new model with explicit capabilities and native route", async () => {
    const { fetcher, posts, onSaved } = setup({ exists: false });
    await fill(false);
    expect(screen.getByLabelText("输入售价")).toHaveValue("");
    for (const [label, value] of [["输入售价", "5"], ["输出售价", "10"], ["上下文长度", "32768"]]) fireEvent.change(screen.getByLabelText(label), { target: { value } });
    fireEvent.click(screen.getByLabelText("视觉输入")); fireEvent.click(screen.getByLabelText("流式输出"));
    fireEvent.change(screen.getByLabelText(/account-a Priority/), { target: { value: "100" } });
    fireEvent.change(screen.getByLabelText(/account-a Weight/), { target: { value: "7" } });
    await preview(); await apply(); await waitFor(() => expect(onSaved).toHaveBeenCalledOnce());
    expect(posts()).toHaveLength(1);
    expect(posts()[0][0]).toBe("/admin/api/models");
    expect(JSON.parse(String(posts()[0][1]?.body))).toMatchObject({ type: "text", pricing_unit: "per_token", api_format: "openai", priority: 100, weight: 7, max_context: 32768, supports_vision: true, supports_streaming: true, supports_thinking: false });
    expect(fetcher.mock.calls.some(([url]) => url.endsWith(`/${first.id}/models`))).toBe(false);
    expect(screen.getByText("真实调用：NOT_RUN · 计费核验：NOT_RUN")).toBeInTheDocument();
  });
  it("supports backup priorities and same-priority weighted sharing without changing public prices", async () => {
    const { posts, onSaved } = setup(); await fill();
    fireEvent.change(screen.getByLabelText(/account-a Priority/), { target: { value: "100" } });
    fireEvent.change(screen.getByLabelText(/account-b Priority/), { target: { value: "50" } });
    fireEvent.change(screen.getByLabelText(/account-b Weight/), { target: { value: "9" } });
    await preview(); await apply(); await waitFor(() => expect(onSaved).toHaveBeenCalledOnce());
    expect(posts().map(([, init]) => JSON.parse(String(init?.body)).priority)).toEqual([100, 50]);
    expect(JSON.parse(String(posts()[1][1]?.body)).weight).toBe(9);
    expect(posts().every(([, init]) => !Object.hasOwn(JSON.parse(String(init?.body)), "input_price"))).toBe(true);
  });
  it("rejects changing routing shared by existing mappings before writing", async () => {
    const { posts } = setup({ mappings: [{ model: "other", priority: 7, weight: 1 }] }); await fill(false);
    fireEvent.change(screen.getByLabelText(/account-a Priority/), { target: { value: "8" } });
    fireEvent.click(screen.getByRole("button", { name: "预览模型价格与映射" }));
    await screen.findByText(/已有路由参数必须保留/); expect(posts()).toHaveLength(0);
  });
  it("rejects unknown costs and invalid native weights before any write", async () => {
    const { posts } = setup(); await fill(false);
    fireEvent.change(screen.getByLabelText("account-a / known 输入成本"), { target: { value: "" } });
    fireEvent.click(screen.getByRole("button", { name: "预览模型价格与映射" }));
    await screen.findByRole("alert"); expect(posts()).toHaveLength(0);
    fireEvent.change(screen.getByLabelText("account-a / known 输入成本"), { target: { value: "2" } });
    fireEvent.change(screen.getByLabelText(/account-a Weight/), { target: { value: "0" } });
    fireEvent.click(screen.getByRole("button", { name: "预览模型价格与映射" }));
    await screen.findByText(/请检查变更原因与映射资料/); expect(posts()).toHaveLength(0);
  });
  it("keeps an ambiguous model response frozen instead of creating another model", async () => {
    let attempts = 0;
    const { posts, onSaved } = setup({ exists: false, write: async () => ++attempts === 1 ? data({ model: "different" }) : data({ model: "known" }) });
    await fill(false);
    for (const [label, value] of [["输入售价", "5"], ["输出售价", "10"], ["上下文长度", "32768"]]) fireEvent.change(screen.getByLabelText(label), { target: { value } });
    await preview(); await apply(); await screen.findByText(/保存结果未知/);
    expect(screen.getByLabelText("account-a / known 输入成本")).toBeDisabled();
    const retry = screen.getByRole("button", { name: "使用原请求与幂等键重试" });
    await waitFor(() => expect(retry).toBeEnabled()); fireEvent.click(retry);
    await waitFor(() => expect(onSaved).toHaveBeenCalledOnce());
    expect(posts()).toHaveLength(2); expect(posts()[0][1]).toEqual(posts()[1][1]);
  });
});

describe("U2 session reset", () => {
  it("does not carry prior model capabilities or pricing confirmations into another session", async () => {
    setup(); await fill(false);
    fireEvent.click(screen.getByLabelText("视觉输入"));
    fireEvent.change(screen.getByLabelText("输入售价"), { target: { value: "9" } });
    const close = screen.getAllByRole("button", { name: "关闭" }).find(button => button.textContent === "关闭")!;
    fireEvent.click(close);
    fireEvent.click(screen.getByRole("button", { name: /选择已有活动渠道/ }));
    await screen.findByRole("button", { name: "获取 account-a 模型" });
    expect(screen.getByLabelText("视觉输入")).not.toBeChecked();
    expect(screen.getByLabelText("输入售价")).toHaveValue("");
    expect(screen.getByLabelText("变更原因")).toHaveValue("");
  });
});
