"use client";
import { useEffect, useState } from "react";
import { modelStatusResponseSchema } from "@/lib/schemas";
import type { z } from "zod";
const labels = {CONFIGURED:"基础配置已同步，实际可用性待验证", PAUSED:"已暂停", PRICING_MISSING:"必要计价缺失", NO_SYNCED_CHANNEL:"暂无有效同步渠道"};
export function ModelStatus() {
 const [data,setData]=useState<z.infer<typeof modelStatusResponseSchema>|null>(null);
 const [error,setError]=useState(false);
 useEffect(()=>{
  const controller=new AbortController();
  fetch("/api/models/status",{credentials:"same-origin",cache:"no-store",signal:controller.signal}).then(async response=>{
   if(!response.ok) throw new Error("unavailable");
   const parsed=modelStatusResponseSchema.parse(await response.json());
   if(!controller.signal.aborted) setData(parsed);
  }).catch(()=>{if(!controller.signal.aborted) setError(true);});
  return ()=>controller.abort();
 },[]);
 return <section className="panel" aria-label="已发布模型状态"><h2>已发布模型状态</h2><p>已发布不代表上游持续可用；配置状态不等于真实推理验收。普通密钥默认使用现有分组模型，无需逐个授权。</p>
 {error?<p role="status">模型状态暂不可核验，请稍后刷新。</p>:data===null?<p>正在读取模型状态…</p>:data.data.length===0?<p>暂无已发布模型。</p>:<ul>{data.data.map(row=><li key={row.model}><code>{row.model}</code> · {labels[row.reason]}</li>)}</ul>}
 </section>;
}
