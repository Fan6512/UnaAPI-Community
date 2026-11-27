"use client";
import { ModelStatus } from "@/components/model-status";
import { useCallback, useState } from "react";
import type { CatalogModel, ModelType } from "@/lib/model-types";
import { MODEL_TYPES } from "@/lib/model-types";

const TYPE_LABELS: Record<ModelType, string> = {
  text: "文本",
  image: "图像",
  video: "视频",
  embedding: "向量",
  audio: "音频",
  rerank: "重排",
  moderation: "内容审核",
};

const CAP_LABELS: Record<string, string> = {
  vision: "视觉",
  function_calling: "函数调用",
  json_mode: "JSON 模式",
  thinking: "推理",
  streaming: "流式输出",
};

function fmtCtx(n: number): string {
  if (n >= 1_000_000) return `${Math.round(n / 1_000_000)}M`;
  if (n >= 1_000) return `${Math.round(n / 1_000)}K`;
  return `${n}`;
}

interface Props {
  initialModels: CatalogModel[];
  initialError?: string;
}

export function ModelsClient({ initialModels, initialError = "" }: Props) {
  const [items, setItems] = useState<CatalogModel[]>(initialModels);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState(initialError);
  const [typeFilter, setTypeFilter] = useState<ModelType | "">("");

  const reload = useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      const res = await fetch("/api/models");
      if (!res.ok) throw new Error(`HTTP ${res.status}`);
      const json = (await res.json()) as unknown;
      if (
        json !== null &&
        typeof json === "object" &&
        "data" in json &&
        Array.isArray((json as { data: unknown }).data)
      ) {
        setItems((json as { data: CatalogModel[] }).data);
      } else {
        throw new Error("响应格式异常");
      }
    } catch (e) {
      setError(
        e instanceof Error ? e.message : "模型目录加载失败，请稍后重试。"
      );
    } finally {
      setLoading(false);
    }
  }, []);

  const filtered = typeFilter
    ? items.filter((m) => m.type === typeFilter)
    : items;

  return (
    <div className="models-content">
      <div className="models-heading">
        <p className="eyebrow">MODEL CATALOG</p>
        <h1>模型广场</h1>
        <p>浏览可用模型，通过标准 OpenAI 兼容 API 接入业务场景。</p>
      </div>

      <ModelStatus />
      {error ? (
        <div className="catalog-state">
          <h2>目录暂时不可用</h2>
          <p>{error}</p>
          <button
            className="button button--outline"
            style={{ marginTop: 20, minWidth: 120 }}
            disabled={loading}
            onClick={reload}
          >
            {loading ? "加载中…" : "重新加载"}
          </button>
        </div>
      ) : (
        <>
          <div className="models-filter">
            <select
              value={typeFilter}
              onChange={(e) =>
                setTypeFilter(e.target.value as ModelType | "")
              }
              aria-label="按类型筛选"
            >
              <option value="">全部类型</option>
              {MODEL_TYPES.map((t) => (
                <option key={t} value={t}>
                  {TYPE_LABELS[t] ?? t}
                </option>
              ))}
            </select>
            {typeFilter && (
              <button
                className="secondary-button"
                style={{ height: 38, padding: "0 12px", fontSize: 11 }}
                onClick={() => setTypeFilter("")}
              >
                清除筛选
              </button>
            )}
          </div>

          {filtered.length === 0 ? (
            <div className="catalog-state">
              <h2>暂无模型</h2>
              <p>当前类型筛选下没有可用模型。</p>
            </div>
          ) : (
            <div className="models-inner-grid">
              {filtered.map((m) => (
                <article key={m.model} className="model-card">
                  <div className="model-card__top">
                    <small>{TYPE_LABELS[m.type] ?? m.type}</small>
                    {m.playground_supported && <small>Playground</small>}
                  </div>
                  <div>
                    <h2>{m.display_name}</h2>
                    <code className="model-alias">{m.model}</code>
                  </div>
                  {m.capabilities.length > 0 && (
                    <div className="tag-list" aria-label="模型能力">
                      {m.capabilities.map((cap) => (
                        <span key={cap}>{CAP_LABELS[cap] ?? cap}</span>
                      ))}
                    </div>
                  )}
                  <dl>
                    <div>
                      <dt>上下文</dt>
                      <dd>{fmtCtx(m.max_context)} tokens</dd>
                    </div>
                    <div>
                      <dt>接口格式</dt>
                      <dd>
                        {m.api_format === "openai" ? "OpenAI 兼容" : "自定义"}
                      </dd>
                    </div>
                  </dl>
                </article>
              ))}
            </div>
          )}
        </>
      )}
    </div>
  );
}
