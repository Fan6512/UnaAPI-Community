"use client";

import { useState, useEffect, useRef } from "react";
import { ArrowRight, CheckCircle2, LoaderCircle, ShieldCheck } from "lucide-react";
import { QRCodeSVG } from "qrcode.react";
import { publicOrderSchema } from "@/lib/recharge-code";
import { detectCheckoutEnvironment, isTrustedCashierUrl, navigateToCashier, type CheckoutEnvironment } from "@/lib/payment-environment";

export type PaymentMethod = "alipay" | "wechat" | "scan";

interface RechargeFormProps {
  publicCode?: string;
  publicEnabled?: boolean;
  accountStorageKey?: string;
  onCredited?: () => void;
  onSubmit?: (method: PaymentMethod, amount: number) => Promise<void>;
}

const presetAmounts = [10, 20, 50, 100, 200, 500] as const;

const paymentMethods = [
  { id: "scan" as const, name: "扫码支付", hint: "支持微信和支付宝扫一扫", mark: "扫", minAmount: 1 },
  {
    id: "alipay" as const,
    name: "支付宝",
    hint: "推荐使用支付宝扫码支付",
    mark: "支",
    minAmount: 1
  },
  {
    id: "wechat" as const,
    name: "微信支付",
    hint: "使用微信扫一扫完成支付",
    mark: "微",
    minAmount: 1
  },
];

export function RechargeForm({ onSubmit, onCredited, publicCode, publicEnabled = true, accountStorageKey }: RechargeFormProps) {
  const [selectedPreset, setSelectedPreset] = useState<number | null>(100);
  const [customAmount, setCustomAmount] = useState<string>("");
  const [selectedPaymentMethod, setPaymentMethod] = useState<PaymentMethod>(publicCode ? "scan" : "alipay");
  const [loading, setLoading] = useState(false);
  const [notice, setNotice] = useState("");
  const [confirmUnpaid, setConfirmUnpaid] = useState(false);
  const [paymentEnvironment, setPaymentEnvironment] = useState<CheckoutEnvironment>("other");
  const [canPersistOrder, setCanPersistOrder] = useState(true);
  const resumedOrderNo = useRef("");
  const cashierHandoffOrder = useRef("");
  const cashierPageWasLeft = useRef(false);
  const checkingCashierReturn = useRef(false);
  const submitting = useRef(false);
  const [enabledMethods, setEnabledMethods] = useState<PaymentMethod[]>([]);
  const [order, setOrder] = useState<{ order_no: string; payment_url: string; status: string; amount: number; payment_method: PaymentMethod | "" } | null>(null);
  const statusToken = useRef("");
  const latestOrder = useRef(order);
  latestOrder.current = order;
  const storageKey = publicCode ? `una-recharge:${publicCode}` : accountStorageKey ? `una-recharge:account:${accountStorageKey}` : "";
  // The public recharge code uses one aggregate route, regardless of stale
  // local selection or the order in which return/status and resolve complete.
  const aggregatePayment = Boolean(publicCode) || enabledMethods.includes("scan");
  const paymentMethod: PaymentMethod = aggregatePayment ? "scan" : selectedPaymentMethod;
  const paymentLabel = aggregatePayment ? "微信 / 支付宝" : paymentMethods.find(m => m.id === paymentMethod)?.name || "支付方式";
  // A cashier URL must be trusted for THIS order, for every payment surface.
  // This derived value resets automatically when a different order is loaded.
  const cashierTrusted = !order || isTrustedCashierUrl(order.payment_url, order.order_no, order.amount);
  const directPay = Boolean(storageKey) && canPersistOrder && cashierTrusted && (paymentEnvironment === "wechat" || paymentEnvironment === "alipay");

  useEffect(() => { setPaymentEnvironment(detectCheckoutEnvironment(navigator.userAgent)); }, []);

  useEffect(() => {
    if (!storageKey) return;
    let raw: string | null;
    try {
      raw = sessionStorage.getItem(storageKey);
    } catch {
      // Storage being blocked differs from an invalid/stale stored value.
      setCanPersistOrder(false);
      return;
    }
    if (!raw) return;
    let saved: unknown;
    try { saved = JSON.parse(raw); }
    catch { return; /* Malformed old data must not disable direct payment for a fresh order. */ }
    const parsed = publicOrderSchema.safeParse((saved as { order?: unknown })?.order);
    const savedToken = (saved as { token?: unknown })?.token;
    if (parsed.success && (!publicCode || (typeof savedToken === "string" && /^[a-f0-9]{64}$/.test(savedToken)))) {
      if (publicCode) statusToken.current = savedToken as string;
      if ((saved as { cashier_handoff?: unknown })?.cashier_handoff === true && parsed.data.status === "pending") {
        cashierHandoffOrder.current = parsed.data.order_no;
        cashierPageWasLeft.current = true; // Page was loaded again after an external cashier.
      }
      resumedOrderNo.current = parsed.data.order_no;
      setOrder(parsed.data);
      setSelectedPreset(null);
      setCustomAmount((parsed.data.amount / 100).toFixed(2));
      setPaymentMethod(parsed.data.payment_method || "scan");
    }
  }, [storageKey, publicCode]);
  useEffect(() => {
    if (!storageKey || !order || (publicCode && !statusToken.current)) return;
    try {
      sessionStorage.setItem(storageKey, JSON.stringify({
        order, ...(publicCode ? { token: statusToken.current } : {}),
        ...(cashierHandoffOrder.current === order.order_no ? { cashier_handoff: true } : {}),
      }));
    }
    catch { setCanPersistOrder(false); /* Fall back to QR if browser storage is blocked. */ }
  }, [storageKey, publicCode, order]);
  async function queryStatus(orderNo: string) {
    if (!publicCode) return fetch(`/api/payments/orders/${orderNo}`, { cache: "no-store" });
    return fetch("/api/public/recharge/status", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ order_no: orderNo, status_token: statusToken.current }), cache: "no-store" });
  }
  function unwrap(data: any) { return publicCode ? data.order : data; }
  function applyConfirmedStatus(data: { order_no?: string; status?: string }, expectedOrderNo: string) {
    if (data.order_no !== expectedOrderNo || !["paid", "credited", "failed", "cancelled", "expired"].includes(data.status ?? "")) return;
    const current = latestOrder.current;
    if (!current || current.order_no !== expectedOrderNo || current.status === "credited" || current.status === data.status) return;
    latestOrder.current = { ...current, status: data.status! };
    setOrder(latestOrder.current);
    setNotice(data.status === "credited" ? "充值已到账" : data.status === "paid" ? "付款已确认，正在处理到账，请勿重复支付" : "订单已结束，请重新创建订单");
  }

  useEffect(() => {
    let active = true;
    fetch(publicCode ? "/api/public/recharge/resolve" : "/api/payments/methods", publicCode ? { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ code: publicCode }), cache: "no-store" } : { cache: "no-store" }).then(async (response) => {
      if (response.status === 401 && !publicCode) {
        if (active) window.location.assign("/api/auth/session?return=/console/billing");
        return;
      }
      if (!response.ok) throw new Error();
      const data = await response.json();
      if (active && Array.isArray(data.methods)) {
        const methods = data.methods.filter((m: string) => m === "alipay" || m === "wechat" || m === "scan");
        setEnabledMethods(methods);
        if (methods.includes("scan")) setPaymentMethod("scan");
      }
    }).catch(() => { if (active) setNotice("支付服务暂不可用，请稍后重试"); });
    return () => { active = false; };
  }, [publicCode]);

  useEffect(() => {
    if (!order || !["pending", "paid"].includes(order.status)) return;
    let active = true;
    let querying = false;
    async function poll() {
      if (querying) return;
      querying = true;
      try {
        const response = await queryStatus(order!.order_no);
        if (!response.ok) return;
        const data = unwrap(await response.json());
        if (active) applyConfirmedStatus(data, order!.order_no);
      } catch { /* Keep the existing order when connectivity is uncertain. */ }
      finally { querying = false; }
    }
    function onVisible() { if (document.visibilityState === "visible") void poll(); }
    // Newly created orders keep the original polling interval. Restored orders
    // need a prompt status check after returning from the third-party cashier.
    if (resumedOrderNo.current === order.order_no) {
      resumedOrderNo.current = "";
      void poll();
    }
    const timer = setInterval(() => void poll(), 5000);
    window.addEventListener("pageshow", poll);
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      active = false;
      clearInterval(timer);
      window.removeEventListener("pageshow", poll);
      document.removeEventListener("visibilitychange", onVisible);
    };
  }, [order?.order_no, order?.status]);

  // The provider does not expose a usable CloseOrder operation. This abandons
  // the order only in the payer's form; signed callbacks remain authoritative.
  function startFreshPayment(previousOrder: NonNullable<typeof order>) {
    if (latestOrder.current?.order_no !== previousOrder.order_no) return;
    if (["paid", "credited"].includes(latestOrder.current.status)) return;
    const previousToken = statusToken.current;
    if (storageKey) {
      try {
        // Retain a small, private recovery trail for payment that might settle later.
        const key = `${storageKey}:previous`;
        const old = JSON.parse(sessionStorage.getItem(key) || "[]");
        const entries = Array.isArray(old) ? old : [];
        const entry = { order_no: previousOrder.order_no, amount: previousOrder.amount,
          ...(publicCode && /^[a-f0-9]{64}$/.test(previousToken) ? { token: previousToken } : {}) };
        sessionStorage.setItem(key, JSON.stringify([...entries.filter((x: {order_no?: string}) => x?.order_no !== entry.order_no), entry].slice(-5)));
      } catch { /* Broken or unwritable history must not preserve an abandoned active order. */ }
      // Deliberately independent: even if parsing or writing history fails,
      // clear the active order so a page reload cannot restore it.
      try { sessionStorage.removeItem(storageKey); }
      catch { /* Storage may be blocked; clearing the visible form still works. */ }
    }
    cashierHandoffOrder.current = "";
    cashierPageWasLeft.current = false;
    resumedOrderNo.current = "";
    statusToken.current = "";
    latestOrder.current = null;
    setOrder(null);
    setSelectedPreset(null);
    setCustomAmount("");
    setPaymentMethod(publicCode || enabledMethods.includes("scan") ? "scan" : enabledMethods[0] || "alipay");
    setConfirmUnpaid(false);
    setNotice("已返回金额选择。旧付款页面不再使用，但原订单可能仍可付款；请勿重复支付。");
  }

  async function reconcileCashierReturn() {
    const current = latestOrder.current;
    if (!current || current.status !== "pending" || !cashierPageWasLeft.current ||
        cashierHandoffOrder.current !== current.order_no || checkingCashierReturn.current) return;
    checkingCashierReturn.current = true;
    try {
      const response = await queryStatus(current.order_no);
      if (!response.ok) throw new Error("STATUS_UNAVAILABLE");
      const data = unwrap(await response.json());
      if (data?.order_no !== current.order_no || !["pending", "paid", "credited", "failed", "cancelled", "expired"].includes(data.status)) throw new Error("STATUS_INVALID");
      if (latestOrder.current?.order_no !== current.order_no) return;
      if (data.status === "paid" || data.status === "credited") {
        cashierHandoffOrder.current = "";
        cashierPageWasLeft.current = false;
        applyConfirmedStatus(data, current.order_no);
      } else {
        startFreshPayment(current);
      }
    } catch {
      if (latestOrder.current?.order_no === current.order_no) {
        setNotice("暂无法核实原订单状态。可点击「重新选择金额」退出旧付款页面；已付款请勿重复支付。");
      }
    } finally {
      checkingCashierReturn.current = false;
    }
  }

  useEffect(() => {
    // Attach even before order creation: some webviews navigate away before
    // React commits the pending-order render.
    const onHidden = () => {
      if (cashierHandoffOrder.current) cashierPageWasLeft.current = true;
    };
    const onVisible = () => {
      if (document.visibilityState === "hidden") onHidden();
      else if (document.visibilityState === "visible") void reconcileCashierReturn();
    };
    const onPageShow = () => { void reconcileCashierReturn(); };
    const onPageHide = () => { onHidden(); };
    document.addEventListener("visibilitychange", onVisible);
    window.addEventListener("pageshow", onPageShow);
    window.addEventListener("pagehide", onPageHide);
    // After a full navigation back, the saved handoff marker survives remount.
    if (order?.status === "pending" && cashierPageWasLeft.current) void reconcileCashierReturn();
    return () => {
      document.removeEventListener("visibilitychange", onVisible);
      window.removeEventListener("pageshow", onPageShow);
      window.removeEventListener("pagehide", onPageHide);
    };
  }, [order?.order_no, order?.status]);

  async function checkPaymentStatus() {
    const current = latestOrder.current;
    if (!current || !["pending", "paid"].includes(current.status)) return;
    try {
      const response = await queryStatus(current.order_no);
      if (!response.ok) throw new Error();
      const data = unwrap(await response.json());
      if (data.order_no !== current.order_no) throw new Error();
      if (data.status === "pending") setNotice("暂未确认付款，请稍后查询，勿重复支付");
      else applyConfirmedStatus(data, current.order_no);
    } catch { setNotice("暂时无法确认到账，请保留当前订单稍后重试"); }
  }


  const notifiedOrder = useRef("");
  useEffect(() => {
    if (order?.status === "credited" && notifiedOrder.current !== order.order_no) {
      notifiedOrder.current = order.order_no;
      onCredited?.();
    }
  }, [order?.order_no, order?.status, onCredited]);

  // Calculate actual amount (preset takes priority)
  const amount = selectedPreset ?? (parseFloat(customAmount) || 0);
  const selectedMethod = paymentMethods.find((m) => m.id === paymentMethod) ?? paymentMethods[0];
  const awaitingPayment = ["pending", "paid"].includes(order?.status ?? "");
  const validPayment = (!publicCode || publicEnabled) && amount >= 1 && amount <= 99_999_999.99 && !loading && enabledMethods.includes(paymentMethod);
  const canPay = validPayment && !["pending", "paid"].includes(order?.status ?? "");

  useEffect(() => { setConfirmUnpaid(false); }, [order?.order_no, order?.status]);

  function handlePresetClick(preset: number) {
    if (loading || awaitingPayment) return;
    setOrder(null);
    setSelectedPreset(preset);
    setCustomAmount("");
    setNotice("");
  }

  function handleCustomAmountChange(value: string) {
    if (loading || awaitingPayment) return;
    // Allow only numbers and one decimal point
    if (value === "" || /^\d*\.?\d{0,2}$/.test(value)) {
      setOrder(null);
      setCustomAmount(value);
      setSelectedPreset(null);
      setNotice("");
    }
  }

  function handleMethodSelect(method: PaymentMethod) {
    if (loading || awaitingPayment) return;
    setOrder(null);
    setPaymentMethod(method);
    setNotice("");
  }

  async function handleSubmit(replace = false) {
    if (submitting.current || !(replace ? validPayment && order?.status === "pending" && confirmUnpaid : canPay)) return;

    submitting.current = true;
    setLoading(true);
    setNotice("");
    try {
      if (replace && order) {
        const statusResponse = await queryStatus(order.order_no);
        if (!statusResponse.ok) throw new Error();
        const status = unwrap(await statusResponse.json());
        if (status.order_no !== order.order_no || !["pending", "paid", "credited", "failed", "cancelled", "expired"].includes(status.status)) throw new Error();
        const current = latestOrder.current;
        const confirmed = status.status === "credited" || current?.status === "credited" ? "credited"
          : status.status === "paid" || current?.status === "paid" ? "paid" : null;
        if (confirmed) {
          latestOrder.current = { ...order, status: confirmed };
          setOrder(latestOrder.current);
          setNotice(confirmed === "credited" ? "充值已到账" : "付款已确认，正在处理到账，请勿重复支付");
          return;
        }
        // shortcut: 当前友钱查单仅返回本地状态，远端查单接通前仍需用户确认未付款。
      }
      // A replacement must never silently change a restored order's amount or method.
      const submitMethod = replace && order ? (order.payment_method || "scan") : paymentMethod;
      const [whole, fraction = ""] = (selectedPreset === null ? customAmount : String(selectedPreset)).split(".");
      const cents = replace && order ? order.amount : Number(whole) * 100 + Number(fraction.padEnd(2, "0"));
      const body = { amount: cents, ...(submitMethod === "scan" ? {} : { payment_method: submitMethod }), ...(publicCode ? { code: publicCode } : {}) };
      const response = await fetch(publicCode ? "/api/public/recharge/orders" : "/api/payments/orders", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
      if (!response.ok) throw new Error();
      const payload = await response.json();
      if (publicCode && !/^[a-f0-9]{64}$/.test(payload.status_token)) throw new Error();
      const data = unwrap(payload);
      if (!/^M\d{19}$/.test(data.order_no) || typeof data.payment_url !== "string" || !data.payment_url || data.amount !== cents || data.payment_method !== (submitMethod === "scan" ? "" : submitMethod) || data.status !== "pending") throw new Error();
      if (replace && data.order_no === order?.order_no) throw new Error();
      if (replace && ["paid", "credited"].includes(latestOrder.current?.status ?? "")) {
        setNotice(latestOrder.current?.status === "credited" ? "充值已到账" : "付款已确认，正在处理到账，请勿重复支付");
        return;
      }
      if (publicCode) statusToken.current = payload.status_token;
      latestOrder.current = data;
      setOrder(data);
      // An explicit mobile tap creates exactly one order, persists it and opens its cashier.
      // A restored pending order never navigates automatically during page mount.
      const shouldRedirect = !replace && directPay;
      let persisted = !storageKey;
      if (storageKey) {
        try {
          sessionStorage.setItem(storageKey, JSON.stringify({ order: data, ...(publicCode ? { token: statusToken.current } : {}) }));
          persisted = true;
        } catch {
          setCanPersistOrder(false);
          setNotice("浏览器无法保存订单，已切换二维码；请用另一设备扫码付款");
        }
      }
      setConfirmUnpaid(false);
      const newCashierTrusted = isTrustedCashierUrl(data.payment_url, data.order_no, data.amount);
      if (!newCashierTrusted) {
        setNotice("支付链接安全校验失败，已禁止跳转和二维码付款，请联系客服");
      } else if (replace) {
        setNotice("已生成新付款码，请仅使用新码付款");
      }
      await onSubmit?.(submitMethod, cents / 100);
      if (shouldRedirect && persisted && newCashierTrusted) openMobileCashier(data);
    } catch {
      setNotice(replace && latestOrder.current?.status === "credited" ? "充值已到账"
        : replace && latestOrder.current?.status === "paid" ? "付款已确认，正在处理到账，请勿重复支付"
        : replace ? "未能重新生成付款码，请等待到账确认或联系客服" : "创建支付订单失败，请稍后重试");
    } finally { submitting.current = false; setLoading(false); }
  }

  function openMobileCashier(current = latestOrder.current) {
    if (!storageKey || !canPersistOrder || !current || current.status !== "pending") return;
    if (!isTrustedCashierUrl(current.payment_url, current.order_no, current.amount)) {
      setNotice("支付链接安全校验失败，已禁止跳转和二维码付款，请联系客服");
      return;
    }
    if (publicCode && !/^[a-f0-9]{64}$/.test(statusToken.current)) {
      setCanPersistOrder(false);
      setNotice("订单恢复凭证异常，已切换二维码，请勿离开页面");
      return;
    }
    try {
      sessionStorage.setItem(storageKey, JSON.stringify({ order: current, ...(publicCode ? { token: statusToken.current } : {}), cashier_handoff: true }));
    } catch {
      setCanPersistOrder(false);
      setNotice("浏览器无法保存订单，已显示二维码供另一设备扫码");
      return;
    }
    cashierHandoffOrder.current = current.order_no;
    cashierPageWasLeft.current = false;
    navigateToCashier(current.payment_url);
  }

  const submitLabel = loading
    ? (directPay ? "正在前往支付..." : "生成中...")
    : directPay ? "立即支付"
    : paymentMethod === "scan" ? "生成付款码" : `确认${selectedMethod.name}支付`;

  return (
    <section id="recharge" className="billing-recharge" aria-labelledby="recharge-title">
      <h2 id="recharge-title">{publicCode ? "为收款账户充值" : "账户充值"}</h2>
      <div className="checkout-grid">
        <section className="checkout-order" aria-label="选择充值金额和支付方式">
          <div className="checkout-block">
            <div className="checkout-block__title">
              <b>选择充值金额</b>
              <small>{awaitingPayment ? "付款码已生成，订单金额固定" : "金额单位：人民币元"}</small>
            </div>
            <div className="checkout-amounts" role="group" aria-label="充值金额">
              {presetAmounts.map((preset) => (
                <button
                  key={preset}
                  type="button"
                  className={selectedPreset === preset ? "active" : ""}
                  aria-pressed={selectedPreset === preset}
                  onClick={() => handlePresetClick(preset)}
                  disabled={loading || awaitingPayment}
                >
                  <span>¥</span>
                  {preset}
                </button>
              ))}
            </div>
            <div style={{ marginTop: "16px" }}>
              <input
                type="text"
                inputMode="decimal"
                aria-label="自定义充值金额"
                placeholder="或输入自定义金额（最低 1 元）"
                value={customAmount}
                onChange={(e) => handleCustomAmountChange(e.target.value)}
                style={{
                  width: "100%",
                  padding: "12px 16px",
                  border: "1px solid var(--line)",
                  borderRadius: "8px",
                  fontSize: "15px",
                  background: selectedPreset === null ? "var(--surface)" : "var(--soft)",
                }}
                disabled={loading || awaitingPayment}
              />
              {customAmount && amount < 1 && (
                <small style={{ display: "block", marginTop: "8px", color: "var(--danger)", fontSize: "13px" }}>
                  最低充值金额为 1 元
                </small>
              )}
            </div>
          </div>

          <div className="checkout-block">
            <div className="checkout-block__title">
              <b>支付方式</b>

            </div>
            <div className="checkout-methods" role="group" aria-label="支付方式">
              {aggregatePayment ? (
                <p className="checkout-scan-support">
                  <ShieldCheck size={20} aria-hidden />
                  <span>
                    <b>微信 / 支付宝</b>
                    <small>{directPay ? "点击立即支付，打开安全收银台" : "支持微信和支付宝，打开任一 App 扫一扫"}</small>
                  </span>
                </p>
              ) : (
                paymentMethods.filter(method => method.id !== "scan" && enabledMethods.includes(method.id)).map(method => (
                  <button key={method.id} type="button"
                    className={(paymentMethod === method.id ? "active " : "") + "method-" + method.id}
                    aria-pressed={paymentMethod === method.id}
                    onClick={() => handleMethodSelect(method.id)}
                    disabled={loading || awaitingPayment}>
                    <span className={"payment-mark payment-mark--" + method.id}>{method.mark}</span>
                    <span><b>{method.name}</b><small>{method.hint}</small></span>
                    <i aria-hidden="true" />
                  </button>
                ))
              )}
            </div>
          </div>

          <p className="checkout-agreement">
            继续支付即表示您已阅读并同意{" "}
            <a href="/legal/recharge-agreement.html">《UnaAPI 充值服务协议》</a>
            ，{publicCode ? "充值码到账计入收款账户活动余额，仅用于 API 消费，不可退款、提现或产生返利。" : "充值余额仅用于平台 API 服务消费。"}
          </p>
        </section>

        <aside
          className={"checkout-payment checkout-payment--" + paymentMethod + (order?.status === "pending" ? " is-pending" : "")}
          aria-label={paymentLabel + "付款"}
        >
          <div className="checkout-payment__top">
            <span className={"payment-mark payment-mark--" + paymentMethod}>
              {selectedMethod.mark}
            </span>
            <div>
              <span>当前支付方式</span>
              <b>{paymentLabel}</b>
            </div>
            <small>{directPay ? "在线支付" : "扫码支付"}</small>
          </div>

          <div className="checkout-payable">
            <span>{order?.status === "credited" ? "到账金额" : "应付金额"}</span>
            <strong>
              <small>¥</small>
              {(order ? order.amount / 100 : amount).toFixed(2)}
            </strong>
            <p>{order?.status === "credited" ? "充值已到账" : order?.status === "paid" ? "付款已确认，请等待到账" : order?.status === "pending" ? (directPay ? "请核对金额，再点击立即支付" : "请核对金额，再扫码付款") : directPay ? "确认金额后点击立即支付" : "确认金额后生成付款码"}</p>
          </div>

          {order?.status === "pending" && (!cashierTrusted ?
            <div className="checkout-qr-wrap" role="alert">
              <p>支付链接安全校验失败，已禁止跳转和二维码付款，请联系客服</p>
              <small>本订单不可用于支付，请不要复制或分享付款地址</small>
            </div> : directPay ?
            <div className="checkout-qr-wrap">
              <button type="button" className="checkout-submit" onClick={() => openMobileCashier()}>立即支付</button>
              <p>将在{paymentEnvironment === "wechat" ? "微信" : "支付宝"}内打开安全收银台</p>
              <small>返回本页可查询到账；未确认前请勿重复付款</small>
            </div> :
            <div className="checkout-qr-wrap">
              <div className="checkout-qr" aria-label="付款二维码">
                <QRCodeSVG value={order.payment_url} size={180} marginSize={4} title="付款二维码" />
              </div>
              <p>{paymentMethod === "scan" ? "使用微信或支付宝扫一扫" : `请使用${selectedMethod.name}扫一扫`}</p>
              <small>付款后等待到账确认，请勿重复支付</small>
              {storageKey && canPersistOrder && <button type="button" className="checkout-regenerate checkout-mobile-direct-link" onClick={() => openMobileCashier()}>
                在当前设备打开收银台
              </button>}
            </div>)}

          {directPay && awaitingPayment && <button type="button" className="checkout-regenerate" onClick={() => void checkPaymentStatus()}>我已完成支付，查询到账</button>}
          {awaitingPayment ? <p className="checkout-payment-status" role="status"><LoaderCircle size={18} aria-hidden /><span>{order?.status === "paid" ? "付款已确认，正在到账" : "等待付款确认"}</span></p>
            : order?.status === "credited" ? <div className="checkout-payment-result"><CheckCircle2 size={36} aria-hidden /><b>充值已到账</b><button type="button" className="checkout-regenerate" onClick={() => { setOrder(null); setNotice(""); }}>继续充值</button></div>
            : <button
            className="checkout-submit"
            onClick={() => handleSubmit()}
            type="button"
            disabled={!canPay}
            style={{
              opacity: canPay ? 1 : 0.6,
              cursor: canPay ? "pointer" : "not-allowed",
            }}
          >
            {submitLabel}{" "}
            <ArrowRight size={14} strokeWidth={2.2} aria-hidden />
          </button>}

          {order?.status === "pending" && <button type="button" className="checkout-regenerate"
            onClick={() => startFreshPayment(order)} disabled={loading}>
            重新选择金额
          </button>}
          {order?.status === "pending" && (
            <details className="checkout-retry">
              <summary>{directPay ? "无法继续付款？" : "无法再次扫码？"}</summary>
              <p>无法继续付款时，可确认未付款后重新生成。旧订单可能仍可支付，请勿重复付款；已付款或结果不确定，请等待到账或联系客服。</p>
              <label>
                <input type="checkbox" checked={confirmUnpaid} disabled={loading} onChange={(e) => setConfirmUnpaid(e.target.checked)} />
                我确认尚未付款
              </label>
              <button type="button" className="checkout-regenerate" aria-busy={loading} disabled={!validPayment || !confirmUnpaid} onClick={() => handleSubmit(true)}>
                重新生成付款码
              </button>
            </details>
          )}

          {notice && notice !== "充值已到账" && (
            <p className="checkout-demo-notice" role="status">
              {notice}
            </p>
          )}

        </aside>
      </div>

    </section>
  );
}
