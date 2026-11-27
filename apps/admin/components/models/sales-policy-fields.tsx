"use client";

import type {SalesPolicy} from "@/lib/model-types";

const defaultPolicy: SalesPolicy = {timezone:"Asia/Shanghai",start:"23:00",end:"06:00",multiplier:"0.5000"};

function fixed(value:string,places:number):bigint|null {
  if(!new RegExp(`^\\d+(?:\\.\\d{1,${places}})?$`).test(value))return null;
  const [whole,fraction=""]=value.split(".");
  return BigInt(whole)*BigInt(10)**BigInt(places)+BigInt(fraction.padEnd(places,"0"));
}
function display(value:bigint|null){return value===null?"—":`${value/BigInt(1_000_000)}.${(value%BigInt(1_000_000)).toString().padStart(6,"0")}`;}
function multiply(value:bigint|null,ratio:bigint|null){return value===null||ratio===null?null:(value*ratio+BigInt(5_000))/BigInt(10_000);}

export function SalesPolicyFields({value,onChange,kind,inputPrice,outputPrice="",cacheHitRatio="1.0000",unitPrice=""}:{value:SalesPolicy|null;onChange:(value:SalesPolicy|null)=>void;kind:"text"|"image";inputPrice:string;outputPrice?:string;cacheHitRatio?:string;unitPrice?:string}){
  const ratio=value?fixed(value.multiplier,4):null;
  const input=multiply(fixed(inputPrice,6),ratio);
  const output=multiply(fixed(outputPrice,6),ratio);
  const image=multiply(fixed(unitPrice,6),ratio);
  return <fieldset className="pricing-fieldset"><legend>每日销售时段</legend>
    <label className="checkbox-field"><input type="checkbox" checked={value!==null} onChange={event=>onChange(event.target.checked?{...defaultPolicy}:null)}/>启用每日闲时售价</label>
    {!value?<p>全天使用基础售价。</p>:<>
      <div className="form-grid"><label>规则时区<input value={value.timezone} onChange={event=>onChange({...value,timezone:event.target.value})}/></label><label>闲时倍率<input inputMode="decimal" value={value.multiplier} onChange={event=>onChange({...value,multiplier:event.target.value})}/></label><label>闲时开始<input type="time" value={value.start} onChange={event=>onChange({...value,start:event.target.value})}/></label><label>闲时结束<input type="time" value={value.end} onChange={event=>onChange({...value,end:event.target.value})}/></label></div>
      <p>开始时刻计入闲时，结束时刻恢复基础价；支持跨午夜。规则按请求接受时间固定，采购成本不打折。</p>
      <div role="status">{kind==="text"?<><p>闲时输入：{display(input)} 元 / 百万 Tokens</p><p>闲时输出：{display(output)} 元 / 百万 Tokens</p><p>闲时缓存输入：{display(multiply(input,fixed(cacheHitRatio,4)))} 元 / 百万 Tokens</p></>:<p>闲时每张：{display(image)} 元</p>}</div>
    </>}
  </fieldset>;
}
