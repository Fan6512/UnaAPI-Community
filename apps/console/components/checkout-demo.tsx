"use client";

import { useMemo, useState } from "react";
import { ArrowRight, ShieldCheck } from "lucide-react";
import { Brand } from "@/components/brand";

export type CheckoutPaymentMethod = "alipay" | "wechat";
export type CreatePaymentOrderPayload = { payment_method: CheckoutPaymentMethod; amount: number };

const amountOptions = [50, 100, 200, 500, 1000] as const;
const methods: Array<{ id: CheckoutPaymentMethod; name: string; hint: string; mark: string }> = [
  { id: "alipay", name: "支付宝", hint: "推荐使用支付宝扫码支付", mark: "支" },
  { id: "wechat", name: "微信支付", hint: "使用微信扫一扫完成支付", mark: "微" },
];

export function buildPaymentOrderPayload(method: CheckoutPaymentMethod, amountYuan: number): CreatePaymentOrderPayload {
  return { payment_method: method, amount: amountYuan * 100 };
}

export function CheckoutDemo() {
  const [method, setMethod] = useState<CheckoutPaymentMethod>("alipay");
  const [amount, setAmount] = useState<number>(100);
  const [notice, setNotice] = useState("");
  const selectedMethod = methods.find((item) => item.id === method) ?? methods[0];
  const payload = useMemo(() => buildPaymentOrderPayload(method, amount), [amount, method]);
  const submitLabel = method === "alipay" ? "确认支付宝支付" : "确认微信支付";

  function selectMethod(next: CheckoutPaymentMethod) {
    setMethod(next);
    setNotice("");
  }

  function selectAmount(next: number) {
    setAmount(next);
    setNotice("");
  }

  function showDemoNotice() {
    setNotice("当前为商户审核演示页面，不会发起真实" + selectedMethod.name + "扣款。支付能力开通后将直接创建订单并展示渠道付款码。");
  }

  return <main className="checkout-page">
    <header className="checkout-header">
      <Brand />
      <div className="checkout-header__actions"><a href="/">返回首页</a><a href="/console/billing">账单与余额</a></div>
    </header>

    <section className="checkout-intro">
      <div><span className="eyebrow">UNAAPI SECURE CHECKOUT</span><h1>余额充值收银台</h1><p>充值余额用于调用 UnaAPI 提供的 AI 模型接口服务，支付成功后实时到账。</p></div>
      <span className="checkout-review-badge"><i /> 商户审核演示</span>
    </section>

    <ol className="checkout-steps" aria-label="充值步骤">
      <li className="done"><span>1</span><div><b>选择服务</b><small>API 调用余额</small></div></li>
      <li className="active"><span>2</span><div><b>确认支付</b><small>支付宝或微信</small></div></li>
      <li><span>3</span><div><b>余额到账</b><small>支付成功后实时入账</small></div></li>
    </ol>

    <div className="checkout-grid">
      <section className="checkout-order" aria-labelledby="checkout-order-title">
        <div className="checkout-section-heading"><div><span className="eyebrow">ORDER DETAILS</span><h2 id="checkout-order-title">确认充值订单</h2></div><span>人民币结算</span></div>

        <dl className="checkout-product">
          <div><dt>商品/服务</dt><dd><b>UnaAPI API 调用余额</b><small>支持文本、图片、视频、Embedding 等 AI 模型接口调用</small></dd></div>
          <div><dt>服务方式</dt><dd>线上即时交付，充值成功后自动计入账户余额</dd></div>
          <div><dt>演示订单号</dt><dd><code>UNA-DEMO-20260718-001</code></dd></div>
          <div><dt>服务提供方</dt><dd>河南熙宛通讯科技有限公司</dd></div>
        </dl>

        <div className="checkout-block">
          <div className="checkout-block__title"><b>选择充值金额</b><small>金额单位：人民币元</small></div>
          <div className="checkout-amounts" role="group" aria-label="充值金额">
            {amountOptions.map((option) => <button aria-pressed={amount === option} className={amount === option ? "active" : ""} key={option} onClick={() => selectAmount(option)} type="button"><span>¥</span>{option}</button>)}
          </div>
        </div>

        <div className="checkout-block">
          <div className="checkout-block__title"><b>选择支付方式</b><small>启用后两种渠道将同时可用</small></div>
          <div className="checkout-methods" role="group" aria-label="支付方式">
            {methods.map((item) => <button aria-pressed={method === item.id} className={(method === item.id ? "active " : "") + "method-" + item.id} key={item.id} onClick={() => selectMethod(item.id)} type="button"><span className={"payment-mark payment-mark--" + item.id}>{item.mark}</span><span><b>{item.name}</b><small>{item.hint}</small></span><i aria-hidden="true" /></button>)}
          </div>
        </div>

        <p className="checkout-agreement">继续支付即表示您已阅读并同意 <a href="/legal/recharge-agreement.html">《UnaAPI 充值服务协议》</a>，充值余额仅用于平台 API 服务消费。</p>
      </section>

      <aside className={"checkout-payment checkout-payment--" + method} aria-label={selectedMethod.name + "付款示例"}>
        <div className="checkout-payment__top"><span className={"payment-mark payment-mark--" + method}>{selectedMethod.mark}</span><div><span>当前支付方式</span><b>{selectedMethod.name}</b></div><small>扫码支付</small></div>
        <div className="checkout-payable"><span>应付金额</span><strong><small>¥</small>{amount.toFixed(2)}</strong><p>订单提交后请在 15 分钟内完成支付</p></div>
        <div className="checkout-qr-wrap">
          <div className="checkout-qr" aria-label="不可支付的审核演示二维码"><span>审核演示<small>不可支付</small></span></div>
          <p>请使用{selectedMethod.name === "支付宝" ? "支付宝" : "微信"}扫一扫</p><small>正式开通后，此处将展示 GoPay 返回的渠道付款码</small>
        </div>
        <button className="checkout-submit" onClick={showDemoNotice} type="button">{submitLabel} <ArrowRight size={14} strokeWidth={2.2} aria-hidden /></button>
        <div className="checkout-safety"><span><ShieldCheck size={15} strokeWidth={2} aria-hidden /></span><p><b>支付安全保障</b><small>支付信息由支付宝或微信支付渠道加密处理，UnaAPI 不保存用户支付密码。</small></p></div>
        {notice && <p className="checkout-demo-notice" role="status">{notice}</p>}
        <span className="checkout-contract" aria-hidden="true" data-payment-payload={JSON.stringify(payload)}>接口参数：{payload.payment_method} · {payload.amount} 分</span>
      </aside>
    </div>

    <footer className="checkout-footer"><span>© 2026 UnaAPI</span><nav><a href="/legal/user-agreement.html">用户协议</a><a href="/legal/privacy-policy.html">隐私政策</a><a href="/legal/recharge-agreement.html">充值协议</a></nav><span>支付能力申请中 · 当前不会产生实际扣款</span></footer>
  </main>;
}
