import { useCallback, useEffect, useState } from "react";
import {
  ArrowSyncRegular,
  BrainCircuitRegular,
  CheckmarkRegular,
  ChevronDownRegular,
  ChevronUpRegular,
  DeleteRegular,
  FlashRegular,
  HistoryRegular,
  ShieldCheckmarkRegular,
  SparkleRegular,
} from "@fluentui/react-icons";
import { api, apiMessage } from "../../api";
import { useI18n } from "../../lib/i18n";
import type { ClassifierSettings, ClassifyLogItem, SMSCategoryItem } from "../../types";
import { Button } from "../ui/Button";
import { Input } from "../ui/Input";
import { Select } from "../ui/Select";
import { Switch } from "../ui/Switch";
import { message } from "../ui/message";
import { CardDecor, CardIcon, CardTitle } from "./Cards";
import { PasswordInput } from "./controls";

const PRESETS: Array<{ label: string; provider: "openai" | "anthropic"; baseUrl: string; model: string }> = [
  { label: "Google Gemini", provider: "openai", baseUrl: "https://generativelanguage.googleapis.com/v1beta/openai", model: "gemini-2.5-flash" },
  { label: "Agnes AI", provider: "openai", baseUrl: "https://apihub.agnes-ai.com/v1", model: "agnes-3.0-flash" },
  { label: "阿里云百炼（北京）", provider: "openai", baseUrl: "https://dashscope.aliyuncs.com/compatible-mode/v1", model: "qwen-plus" },
  { label: "阿里云百炼（新加坡）", provider: "openai", baseUrl: "https://dashscope-intl.aliyuncs.com/compatible-mode/v1", model: "qwen-plus" },
  { label: "DeepSeek", provider: "openai", baseUrl: "https://api.deepseek.com/v1", model: "deepseek-chat" },
  { label: "智谱 BigModel", provider: "openai", baseUrl: "https://open.bigmodel.cn/api/paas/v4", model: "glm-4-flash" },
  { label: "Kimi (Moonshot)", provider: "openai", baseUrl: "https://api.moonshot.cn/v1", model: "moonshot-v1-8k" },
  { label: "本地 Ollama", provider: "openai", baseUrl: "http://127.0.0.1:11434/v1", model: "qwen2.5:7b" },
  { label: "Anthropic", provider: "anthropic", baseUrl: "https://api.anthropic.com", model: "claude-3-5-haiku-latest" },
];

export function SMSClassifierCard() {
  const { t } = useI18n();
  const [loading, setLoading] = useState(true);
  const [settings, setSettings] = useState<ClassifierSettings | null>(null);
  const [enabled, setEnabled] = useState(false);
  const [provider, setProvider] = useState<"openai" | "anthropic">("openai");
  const [baseUrl, setBaseUrl] = useState("");
  const [model, setModel] = useState("");
  const [apiKey, setApiKey] = useState<string | null>(null);
  const [categories, setCategories] = useState<SMSCategoryItem[]>([]);
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState(false);
  const [reclassifying, setReclassifying] = useState(false);
  const [testResult, setTestResult] = useState<{ ok: boolean; text: string } | null>(null);

  const [previewOpen, setPreviewOpen] = useState(false);
  const [previewSender, setPreviewSender] = useState("95588");
  const [previewText, setPreviewText] = useState("【工商银行】您尾号8842的储蓄卡支出 128.00 元，验证码 482913，如有疑问请联系 13812345678。");
  const [previewLoading, setPreviewLoading] = useState(false);
  const [previewOut, setPreviewOut] = useState<{
    sender: string;
    text: string;
    findings: Array<{ kind: string; count: number }>;
    code: string;
    model?: { category: string; confidence: number };
    modelError?: string;
  } | null>(null);

  const [catsOpen, setCatsOpen] = useState(false);
  const [logsOpen, setLogsOpen] = useState(false);
  const [logs, setLogs] = useState<ClassifyLogItem[]>([]);
  const [logsTotal, setLogsTotal] = useState(0);
  const [logsPage, setLogsPage] = useState(1);
  const [logsLoading, setLogsLoading] = useState(false);
  const [expandedLogId, setExpandedLogId] = useState<number | null>(null);

  const applyData = useCallback((d: ClassifierSettings) => {
    setSettings(d);
    setEnabled(d.enabled);
    setProvider(d.provider);
    setBaseUrl(d.baseUrl);
    setModel(d.model);
    setCategories(d.categories || []);
    setApiKey(null);
  }, []);

  const load = useCallback(async () => {
    try {
      const data = await api<ClassifierSettings>("/settings/classifier");
      applyData(data);
    } catch (e) {
      message.error(apiMessage(e));
    } finally {
      setLoading(false);
    }
  }, [applyData]);

  useEffect(() => {
    void load();
  }, [load]);

  const loadLogs = useCallback(async (page = 1) => {
    setLogsLoading(true);
    try {
      const res = await api<{ items: ClassifyLogItem[]; total: number; page: number }>(`/settings/classifier/logs?page=${page}&page_size=15`);
      setLogs(res.items || []);
      setLogsTotal(res.total || 0);
      setLogsPage(res.page || page);
    } catch (e) {
      message.error(apiMessage(e));
    } finally {
      setLogsLoading(false);
    }
  }, []);

  useEffect(() => {
    if (logsOpen) void loadLogs(1);
  }, [logsOpen, loadLogs]);

  const buildPayload = () => ({
    enabled,
    provider,
    baseUrl,
    model,
    categories,
    ...(apiKey !== null ? { apiKey } : {}),
  });

  const onSave = async () => {
    setSaving(true);
    setTestResult(null);
    try {
      const next = await api<ClassifierSettings>("/settings/classifier", {
        method: "PUT",
        body: buildPayload(),
      });
      applyData(next);
      message.success(next.enabled ? t("短信智能分类已开启") : t("短信智能分类设置已保存"));
    } catch (e) {
      message.error(apiMessage(e));
    } finally {
      setSaving(false);
    }
  };

  const onTest = async () => {
    setTesting(true);
    setTestResult(null);
    try {
      const r = await api<{ reply: string; latencyMs: number }>("/settings/classifier/test", {
        method: "POST",
        body: buildPayload(),
      });
      setTestResult({ ok: true, text: `连接成功（${r.latencyMs} ms）：${r.reply}` });
    } catch (e) {
      setTestResult({ ok: false, text: apiMessage(e) });
    } finally {
      setTesting(false);
    }
  };

  const onReclassify = async () => {
    setReclassifying(true);
    try {
      const r = await api<{ affected: number }>("/settings/classifier/reclassify", { method: "POST", body: {} });
      message.success(`已将 ${r.affected} 条短信加入重新分类队列`);
      void load();
    } catch (e) {
      message.error(apiMessage(e));
    } finally {
      setReclassifying(false);
    }
  };

  const runPreview = async (callModel: boolean) => {
    setPreviewLoading(true);
    try {
      const res = await api<NonNullable<typeof previewOut>>("/settings/classifier/preview", {
        method: "POST",
        body: {
          ...buildPayload(),
          sender: previewSender,
          text: previewText,
          callModel,
        },
      });
      setPreviewOut(res);
    } catch (e) {
      message.error(apiMessage(e));
    } finally {
      setPreviewLoading(false);
    }
  };

  return (
    <div className="ui-card group relative overflow-hidden p-8 lg:col-span-2">
      <CardDecor />
      <div className="relative z-10 mb-6 flex flex-col gap-4 sm:flex-row sm:items-center sm:justify-between">
        <div className="flex items-center gap-3">
          <CardIcon>
            <BrainCircuitRegular className="text-[24px]" />
          </CardIcon>
          <CardTitle
            title={t("短信智能分类")}
            subtitle={t("本机脱敏后调用大模型自动归类，支持 OpenAI 兼容接口与 Anthropic")}
          />
        </div>
        <div className="flex items-center gap-3">
          <Switch checked={enabled} disabled={loading} onChange={setEnabled} />
          <span className="text-sm font-medium text-gray-700 dark:text-gray-200">{t("启用智能分类")}</span>
        </div>
      </div>

      {loading ? (
        <div className="py-6 text-sm text-gray-500">{t("正在加载配置…")}</div>
      ) : (
        <div className="relative z-10 space-y-5">
          {settings?.status?.lastError ? (
            <div className="rounded-xl border border-amber-200 bg-amber-50/80 px-4 py-3 text-xs text-amber-800 dark:border-amber-500/30 dark:bg-amber-500/10 dark:text-amber-200">
              {settings.status.lastError}
            </div>
          ) : null}

          <div className="flex flex-wrap items-center gap-2">
            <span className="text-xs font-semibold text-gray-500 dark:text-gray-400">{t("快捷预设：")}</span>
            {PRESETS.map((p) => (
              <button
                key={p.label}
                type="button"
                onClick={() => {
                  setProvider(p.provider);
                  setBaseUrl(p.baseUrl);
                  setModel(p.model);
                  setTestResult(null);
                }}
                className="rounded-full border border-gray-200 bg-gray-50 px-2.5 py-1 text-xs font-medium text-gray-700 transition hover:border-indigo-300 hover:bg-indigo-50/60 dark:border-white/10 dark:bg-white/5 dark:text-gray-200 dark:hover:border-indigo-400/40"
              >
                {p.label}
              </button>
            ))}
          </div>

          <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
            <div className="space-y-1.5">
              <label className="text-xs font-semibold text-gray-600 dark:text-gray-300">{t("接口类型")}</label>
              <Select
                value={provider}
                onChange={(val) => setProvider(val as "openai" | "anthropic")}
                options={[
                  { value: "openai", label: "OpenAI 兼容 (/chat/completions)" },
                  { value: "anthropic", label: "Anthropic (/v1/messages)" },
                ]}
              />
            </div>
            <div className="space-y-1.5">
              <label className="text-xs font-semibold text-gray-600 dark:text-gray-300">{t("模型名称")}</label>
              <Input
                value={model}
                onChange={(e) => setModel(e.target.value)}
                placeholder="例如 qwen-plus / deepseek-chat"
              />
            </div>
            <div className="space-y-1.5">
              <label className="text-xs font-semibold text-gray-600 dark:text-gray-300">Base URL</label>
              <Input
                value={baseUrl}
                onChange={(e) => setBaseUrl(e.target.value)}
                placeholder={provider === "anthropic" ? "https://api.anthropic.com" : "https://dashscope.aliyuncs.com/compatible-mode/v1"}
              />
            </div>
            <div className="space-y-1.5">
              <div className="flex items-center justify-between">
                <label className="text-xs font-semibold text-gray-600 dark:text-gray-300">API Key</label>
                {settings?.hasApiKey && apiKey === null ? (
                  <button
                    type="button"
                    onClick={() => setApiKey("")}
                    className="text-xs text-rose-500 hover:underline"
                  >
                    {t("清除密钥")}
                  </button>
                ) : null}
              </div>
              <PasswordInput
                value={apiKey === null ? "" : apiKey}
                onChange={(val) => setApiKey(val)}
                placeholder={apiKey === null && settings?.hasApiKey ? `已保存 (${settings.apiKeyHint})，留空则保持不变` : "sk-..."}
              />
            </div>
          </div>

          {testResult ? (
            <div
              className={`rounded-xl border px-4 py-2.5 text-xs ${
                testResult.ok
                  ? "border-emerald-200 bg-emerald-50/80 text-emerald-700 dark:border-emerald-500/30 dark:bg-emerald-500/10 dark:text-emerald-300"
                  : "border-rose-200 bg-rose-50/80 text-rose-700 dark:border-rose-500/30 dark:bg-rose-500/10 dark:text-rose-300"
              }`}
            >
              {testResult.text}
            </div>
          ) : null}

          <div className="flex flex-wrap items-center justify-between gap-3 pt-1">
            <div className="flex flex-wrap items-center gap-2 text-xs text-gray-500 dark:text-gray-400">
              <span>已分类 {settings?.status?.classified ?? 0} 条</span>
              <span>·</span>
              <span>大模型判定 {settings?.status?.byModel ?? 0} 条</span>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <Button variant="default" loading={reclassifying} onClick={() => void onReclassify()} icon={<ArrowSyncRegular />}>
                {t("全部重新分类")}
              </Button>
              <Button variant="default" loading={testing} onClick={() => void onTest()} icon={<FlashRegular />}>
                {t("测试连接")}
              </Button>
              <Button variant="primary" loading={saving} onClick={() => void onSave()} icon={<CheckmarkRegular />}>
                {t("保存分类配置")}
              </Button>
            </div>
          </div>

          {/* 隐私脱敏试运行 */}
          <div className="rounded-xl border border-gray-200/80 dark:border-white/10">
            <button
              type="button"
              onClick={() => setPreviewOpen((v) => !v)}
              className="flex w-full items-center justify-between px-4 py-3 text-left text-sm font-semibold text-gray-800 dark:text-gray-100"
            >
              <span className="flex items-center gap-2">
                <ShieldCheckmarkRegular className="text-base text-indigo-500" />
                <span>{t("隐私脱敏与试运行")}</span>
              </span>
              {previewOpen ? <ChevronUpRegular /> : <ChevronDownRegular />}
            </button>
            {previewOpen ? (
              <div className="space-y-3 border-t border-gray-200/80 p-4 dark:border-white/10">
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                  <Input value={previewSender} onChange={(e) => setPreviewSender(e.target.value)} placeholder="发件号码" />
                  <div className="sm:col-span-2">
                    <Input value={previewText} onChange={(e) => setPreviewText(e.target.value)} placeholder="测试短信内容" />
                  </div>
                </div>
                <div className="flex flex-wrap gap-2">
                  <Button size="small" variant="default" loading={previewLoading} onClick={() => void runPreview(false)}>
                    {t("仅查看脱敏结果")}
                  </Button>
                  <Button size="small" variant="primary" loading={previewLoading} onClick={() => void runPreview(true)} icon={<SparkleRegular />}>
                    {t("脱敏并试跑模型")}
                  </Button>
                </div>
                {previewOut ? (
                  <div className="space-y-2 rounded-lg bg-gray-50 p-3 text-xs dark:bg-white/[0.04]">
                    <div><span className="font-semibold">发件号码：</span>{previewOut.sender}</div>
                    <div><span className="font-semibold">模型实际收到：</span>{previewOut.text}</div>
                    {previewOut.findings.length > 0 ? (
                      <div className="flex flex-wrap gap-1.5">
                        {previewOut.findings.map((f) => (
                          <span key={f.kind} className="rounded-md bg-indigo-500/10 px-2 py-0.5 text-[11px] text-indigo-600 dark:text-indigo-300">
                            {f.kind} ×{f.count}
                          </span>
                        ))}
                      </div>
                    ) : null}
                    {previewOut.code ? <div><span className="font-semibold">提取验证码：</span>{previewOut.code}</div> : null}
                    {previewOut.model ? (
                      <div className="text-emerald-600 dark:text-emerald-300">
                        <span className="font-semibold">模型分类结果：</span>
                        {previewOut.model.category}（置信度 {Math.round(previewOut.model.confidence * 100)}%）
                      </div>
                    ) : null}
                    {previewOut.modelError ? <div className="text-rose-500">{previewOut.modelError}</div> : null}
                  </div>
                ) : null}
              </div>
            ) : null}
          </div>

          {/* 分类类别编辑 */}
          <div className="rounded-xl border border-gray-200/80 dark:border-white/10">
            <button
              type="button"
              onClick={() => setCatsOpen((v) => !v)}
              className="flex w-full items-center justify-between px-4 py-3 text-left text-sm font-semibold text-gray-800 dark:text-gray-100"
            >
              <span>{t("分类类别管理")} ({categories.length})</span>
              {catsOpen ? <ChevronUpRegular /> : <ChevronDownRegular />}
            </button>
            {catsOpen ? (
              <div className="space-y-2 border-t border-gray-200/80 p-4 dark:border-white/10">
                {categories.map((cat, idx) => (
                  <div key={idx} className="flex flex-col gap-2 sm:flex-row sm:items-center">
                    <Input
                      className="sm:w-36"
                      value={cat.name}
                      maxLength={12}
                      onChange={(e) => {
                        const next = [...categories];
                        next[idx] = { ...next[idx], name: e.target.value };
                        setCategories(next);
                      }}
                      placeholder="类别名"
                    />
                    <Input
                      className="flex-1"
                      value={cat.description}
                      onChange={(e) => {
                        const next = [...categories];
                        next[idx] = { ...next[idx], description: e.target.value };
                        setCategories(next);
                      }}
                      placeholder="类别说明（给大模型看）"
                    />
                    <Button
                      size="small"
                      variant="text"
                      disabled={categories.length <= 1}
                      onClick={() => setCategories(categories.filter((_, i) => i !== idx))}
                      icon={<DeleteRegular />}
                    />
                  </div>
                ))}
                <div className="flex flex-wrap gap-2 pt-2">
                  <Button
                    size="small"
                    variant="default"
                    onClick={() => setCategories([...categories, { name: "", description: "" }])}
                  >
                    {t("新增类别")}
                  </Button>
                  {settings?.defaultCategories ? (
                    <Button
                      size="small"
                      variant="text"
                      onClick={() => setCategories(settings.defaultCategories)}
                    >
                      {t("恢复默认类别")}
                    </Button>
                  ) : null}
                </div>
              </div>
            ) : null}
          </div>

          {/* 分类调用记录 */}
          <div className="rounded-xl border border-gray-200/80 dark:border-white/10">
            <button
              type="button"
              onClick={() => setLogsOpen((v) => !v)}
              className="flex w-full items-center justify-between px-4 py-3 text-left text-sm font-semibold text-gray-800 dark:text-gray-100"
            >
              <span className="flex items-center gap-2">
                <HistoryRegular className="text-base text-indigo-500" />
                <span>{t("分类调用记录")}</span>
              </span>
              {logsOpen ? <ChevronUpRegular /> : <ChevronDownRegular />}
            </button>
            {logsOpen ? (
              <div className="space-y-3 border-t border-gray-200/80 p-4 dark:border-white/10">
                <div className="flex items-center justify-between text-xs text-gray-500">
                  <span>共 {logsTotal} 条记录</span>
                  <Button size="small" variant="text" loading={logsLoading} onClick={() => void loadLogs(logsPage)} icon={<ArrowSyncRegular />}>
                    {t("刷新")}
                  </Button>
                </div>
                {logs.length === 0 ? (
                  <div className="py-4 text-center text-xs text-gray-400">{t("暂无分类记录")}</div>
                ) : (
                  <div className="divide-y divide-gray-100 dark:divide-white/10">
                    {logs.map((log) => {
                      const expanded = expandedLogId === log.id;
                      return (
                        <div key={log.id} className="py-2 text-xs">
                          <button
                            type="button"
                            onClick={() => setExpandedLogId(expanded ? null : log.id)}
                            className="flex w-full items-center justify-between gap-2 text-left"
                          >
                            <div className="min-w-0 flex-1 truncate">
                              <span className="font-semibold text-gray-800 dark:text-gray-100">
                                {log.error ? "失败" : log.category || "待分类"}
                              </span>
                              <span className="mx-1.5 text-gray-400">·</span>
                              <span className="text-gray-500">{log.source}</span>
                              {log.sender ? <span className="ml-2 text-gray-400">{log.sender}</span> : null}
                            </div>
                            <span className="shrink-0 text-gray-400 tabular-nums">
                              {log.latencyMs > 0 ? `${log.latencyMs}ms · ` : ""}
                              {new Date(log.at).toLocaleString()}
                            </span>
                          </button>
                          {expanded ? (
                            <div className="mt-2 space-y-1 rounded-lg bg-gray-50 p-2.5 text-[11px] dark:bg-white/[0.04]">
                              {log.error ? <div className="text-rose-500">错误：{log.error}</div> : null}
                              {log.rule ? <div>规则：{log.rule}</div> : null}
                              {log.model ? <div>模型：{log.model} ({log.endpoint})</div> : null}
                              {log.prompt ? <pre className="whitespace-pre-wrap break-all text-gray-600 dark:text-gray-300">发出：{log.prompt}</pre> : null}
                              {log.reply ? <pre className="whitespace-pre-wrap break-all text-gray-600 dark:text-gray-300">回复：{log.reply}</pre> : null}
                            </div>
                          ) : null}
                        </div>
                      );
                    })}
                  </div>
                )}
                {logsTotal > 15 ? (
                  <div className="flex justify-end gap-2">
                    <Button size="small" variant="default" disabled={logsPage <= 1} onClick={() => void loadLogs(logsPage - 1)}>
                      上一页
                    </Button>
                    <Button size="small" variant="default" disabled={logsPage * 15 >= logsTotal} onClick={() => void loadLogs(logsPage + 1)}>
                      下一页
                    </Button>
                  </div>
                ) : null}
              </div>
            ) : null}
          </div>
        </div>
      )}
    </div>
  );
}
