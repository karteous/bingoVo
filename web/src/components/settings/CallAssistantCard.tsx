import { useCallback, useEffect, useRef, useState } from "react";
import {
  BotRegular,
  CheckmarkRegular,
  ChevronDownRegular,
  ChevronUpRegular,
  FlashRegular,
  PlayRegular,
  ServerRegular,
  ShieldRegular,
  StopRegular,
} from "@fluentui/react-icons";
import { api, apiMessage } from "../../api";
import { useI18n } from "../../lib/i18n";
import type { CallAssistantSettings, DeviceListItem } from "../../types";
import { Button } from "../ui/Button";
import { Input } from "../ui/Input";
import { Select } from "../ui/Select";
import { Switch } from "../ui/Switch";
import { message } from "../ui/message";
import { CardDecor, CardIcon, CardTitle } from "./Cards";
import { NotificationDeviceScope, PasswordInput } from "./controls";

const GEMINI_MODELS = [
  { id: "gemini-4-live", name: "Gemini 4 Live（推荐，实时原生语音）" },
  { id: "gemini-2.5-flash-native-audio-preview-09-2025", name: "Gemini 2.5 Flash Native Audio" },
  { id: "gemini-2.0-flash-live-001", name: "Gemini 2.0 Flash Live" },
];

const QWEN_MODELS = [
  { id: "qwen3.8-omni-flash-realtime", name: "Qwen3.8 Omni Flash（推荐，支持语义断句）" },
  { id: "qwen3.5-omni-plus-realtime", name: "Qwen3.5 Omni Plus（效果更好）" },
  { id: "qwen3.5-omni-flash-realtime", name: "Qwen3.5 Omni Flash（低延迟）" },
  { id: "qwen3-omni-flash-realtime", name: "Qwen3 Omni Flash（经典版）" },
];

type Voice = { id: string; name: string };

const VOICES_GEMINI: Voice[] = [
  // 女声 (14)
  { id: "Kore", name: "Kore（女声 · 自然坚定，默认）" },
  { id: "Aoede", name: "Aoede（女声 · 柔和清亮）" },
  { id: "Leda", name: "Leda（女声 · 青春清澈）" },
  { id: "Zephyr", name: "Zephyr（女声 · 轻快明亮）" },
  { id: "Sulafat", name: "Sulafat（女声 · 温暖亲切）" },
  { id: "Callirrhoe", name: "Callirrhoe（女声 · 随和自然）" },
  { id: "Autonoe", name: "Autonoe（女声 · 明朗活泼）" },
  { id: "Despina", name: "Despina（女声 · 顺滑流畅）" },
  { id: "Vindemiatrix", name: "Vindemiatrix（女声 · 温和柔美）" },
  { id: "Achernar", name: "Achernar（女声 · 轻柔舒缓）" },
  { id: "Laomedeia", name: "Laomedeia（女声 · 活力明快）" },
  { id: "Erinome", name: "Erinome（女声 · 清晰干练）" },
  { id: "Gacrux", name: "Gacrux（女声 · 成熟稳重）" },
  { id: "Pulcherrima", name: "Pulcherrima（女声 · 利落前卫）" },
  // 男声 (16)
  { id: "Puck", name: "Puck（男声 · 自然活泼）" },
  { id: "Charon", name: "Charon（男声 · 沉稳知性）" },
  { id: "Fenrir", name: "Fenrir（男声 · 浑厚有力）" },
  { id: "Orus", name: "Orus（男声 · 坚定稳重）" },
  { id: "Iapetus", name: "Iapetus（男声 · 清晰干净）" },
  { id: "Umbriel", name: "Umbriel（男声 · 随和放松）" },
  { id: "Enceladus", name: "Enceladus（男声 · 柔和气声）" },
  { id: "Algieba", name: "Algieba（男声 · 顺滑低沉）" },
  { id: "Algenib", name: "Algenib（男声 · 沙哑磁性）" },
  { id: "Rasalgethi", name: "Rasalgethi（男声 · 理性清晰）" },
  { id: "Alnilam", name: "Alnilam（男声 · 沉着坚定）" },
  { id: "Schedar", name: "Schedar（男声 · 平稳舒缓）" },
  { id: "Achird", name: "Achird（男声 · 友好亲近）" },
  { id: "Zubenelgenubi", name: "Zubenelgenubi（男声 · 自然口语）" },
  { id: "Sadachbia", name: "Sadachbia（男声 · 轻快活力）" },
  { id: "Sadaltager", name: "Sadaltager（男声 · 博学沉稳）" },
];

const VOICES_38: Voice[] = [
  { id: "Tina", name: "甜甜 Tina（温暖女声）" },
  { id: "Liora Mira", name: "清欢 Liora Mira（温柔女声）" },
  { id: "Mia", name: "舒然 Mia（温柔女声）" },
  { id: "Katerina", name: "卡捷琳娜 Katerina（成熟女声）" },
  { id: "Raymond", name: "林川野 Raymond（清亮男声）" },
  { id: "Ryan", name: "甜茶 Ryan（男声）" },
  { id: "Cindy", name: "林欣宜 Cindy（台湾口音女声）" },
];

const VOICES_35: Voice[] = [
  ...VOICES_38,
  { id: "Serena", name: "苏瑶 Serena（女声）" },
  { id: "Ethan", name: "晨煦 Ethan（男声）" },
  { id: "Theo Calm", name: "予安 Theo Calm（沉稳男声）" },
];

const VOICES_30: Voice[] = [
  { id: "Cherry", name: "Cherry（女声，默认）" },
  { id: "Jennifer", name: "Jennifer（女声）" },
  { id: "Katerina", name: "Katerina（成熟女声）" },
  { id: "Ethan", name: "Ethan（男声）" },
  { id: "Ryan", name: "Ryan（男声）" },
];

function modelsFor(provider: "gemini" | "qwen") {
  return provider === "qwen" ? QWEN_MODELS : GEMINI_MODELS;
}

function voicesFor(provider: "gemini" | "qwen", model: string): Voice[] {
  if (provider === "gemini") return VOICES_GEMINI;
  if (model.startsWith("qwen3-omni")) return VOICES_30;
  if (model.startsWith("qwen3.5")) return VOICES_35;
  return VOICES_38;
}

type EndpointMode = "auto" | "ap-southeast-1" | "cn-beijing" | "custom";
const REGION_URL = /^wss:\/\/([^./]+)\.(ap-southeast-1|cn-beijing)\.maas\.aliyuncs\.com\/api-ws\/v1\/realtime$/;
const buildRegionURL = (workspace: string, region: string) =>
  `wss://${workspace || "{WorkspaceId}"}.${region}.maas.aliyuncs.com/api-ws/v1/realtime`;

function detectEndpointMode(url: string): EndpointMode {
  if (!url) return "auto";
  const m = url.match(REGION_URL);
  return m ? (m[2] as EndpointMode) : "custom";
}

export function CallAssistantCard({
  devices,
  devicesFailed,
}: {
  devices: DeviceListItem[] | null;
  devicesFailed: boolean;
}) {
  const { t } = useI18n();
  const [loading, setLoading] = useState(true);
  const [data, setData] = useState<CallAssistantSettings | null>(null);
  const [form, setForm] = useState<CallAssistantSettings | null>(null);
  const [apiKey, setApiKey] = useState<string | null>(null);
  const [endpointMode, setEndpointMode] = useState<EndpointMode>("auto");
  const [workspace, setWorkspace] = useState("");
  const [customModel, setCustomModel] = useState(false);
  const [modelOpen, setModelOpen] = useState(false);
  const [limitsOpen, setLimitsOpen] = useState(false);
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState(false);
  const [previewing, setPreviewing] = useState(false);
  const [playingPreview, setPlayingPreview] = useState(false);
  const previewCtxRef = useRef<AudioContext | null>(null);
  const previewSourceRef = useRef<AudioBufferSourceNode | null>(null);
  const [testResult, setTestResult] = useState<{ ok: boolean; text: string } | null>(null);

  const stopPreview = useCallback(() => {
    if (previewSourceRef.current) {
      previewSourceRef.current.onended = null;
      try {
        previewSourceRef.current.stop();
      } catch {
        /* ignore already stopped source */
      }
      previewSourceRef.current.disconnect();
      previewSourceRef.current = null;
    }
    if (previewCtxRef.current) {
      void previewCtxRef.current.close().catch(() => {});
      previewCtxRef.current = null;
    }
    setPlayingPreview(false);
  }, []);

  useEffect(() => () => stopPreview(), [stopPreview]);

  const applyData = useCallback((d: CallAssistantSettings) => {
    const provider = d.provider === "qwen" ? "qwen" : "gemini";
    const normalized = { ...d, provider } as CallAssistantSettings;
    setData(normalized);
    setForm(normalized);
    setEndpointMode(detectEndpointMode(normalized.url));
    setWorkspace(normalized.url.match(REGION_URL)?.[1] ?? normalized.workspaceId ?? "");
    setCustomModel(!modelsFor(provider).some((m) => m.id === normalized.model));
    setApiKey(null);
    if (normalized.problem) setModelOpen(true);
  }, []);

  useEffect(() => {
    void api<CallAssistantSettings>("/settings/assistant")
      .then(applyData)
      .catch((e) => message.error(apiMessage(e)))
      .finally(() => setLoading(false));
  }, [applyData]);

  const set = (patch: Partial<CallAssistantSettings>) => {
    setForm((prev) => (prev ? { ...prev, ...patch } : prev));
    setTestResult(null);
  };

  const payload = () => {
    if (!form) return {};
    return {
      enabled: form.enabled,
      provider: form.provider,
      ringDelaySec: form.ringDelaySec,
      greeting: form.greeting,
      instructions: form.instructions,
      model: form.model,
      voice: form.voice,
      maxDurationSec: form.maxDurationSec,
      url: form.url,
      ownerName: form.ownerName,
      style: form.style,
      discloseAi: form.discloseAi,
      speechRate: form.speechRate,
      dailyLimit: form.dailyLimit,
      perCallerMax: form.perCallerMax,
      maxTurns: form.maxTurns,
      record: form.record,
      keepDays: form.keepDays,
      deviceIds: form.deviceIds,
      ...(apiKey !== null ? { apiKey } : {}),
    };
  };

  const onSave = async () => {
    setSaving(true);
    setTestResult(null);
    try {
      const next = await api<CallAssistantSettings>("/settings/assistant", {
        method: "PUT",
        body: payload(),
      });
      applyData(next);
      message.success(next.enabled ? t("AI 接听助手已开启") : t("AI 接听设置已保存"));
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
      const r = await api<{ latencyMs: number; format: string }>("/settings/assistant/test", {
        method: "POST",
        body: payload(),
      });
      setTestResult({
        ok: true,
        text: `连接成功：${form?.model}，音频格式 ${r.format}，建连耗时 ${r.latencyMs} ms`,
      });
    } catch (e) {
      setTestResult({ ok: false, text: apiMessage(e) });
    } finally {
      setTesting(false);
    }
  };

  const onPreviewVoice = async () => {
    if (playingPreview) {
      stopPreview();
      return;
    }
    stopPreview();
    setPreviewing(true);
    try {
      // 在点击回调同步上下文内创建并解锁 AudioContext，绕开 CSP media-src 对 data: URI 的限制与浏览器自动播放拦截
      const AudioCtx =
        window.AudioContext ||
        (window as unknown as { webkitAudioContext: typeof AudioContext }).webkitAudioContext;
      const ctx = new AudioCtx();
      void ctx.resume().catch(() => {});
      previewCtxRef.current = ctx;

      const r = await api<{ audioBase64: string; mimeType: string }>("/settings/assistant/preview", {
        method: "POST",
        body: payload(),
      });
      if (previewCtxRef.current !== ctx) {
        return;
      }
      if (ctx.state === "suspended") {
        await ctx.resume();
      }
      const bin = atob(r.audioBase64);
      const bytes = new Uint8Array(bin.length);
      for (let i = 0; i < bin.length; i++) {
        bytes[i] = bin.charCodeAt(i);
      }
      const audioBuffer = await ctx.decodeAudioData(bytes.buffer.slice(0));
      if (previewCtxRef.current !== ctx) {
        return;
      }
      const source = ctx.createBufferSource();
      source.buffer = audioBuffer;
      source.connect(ctx.destination);
      previewSourceRef.current = source;
      source.onended = () => {
        if (previewSourceRef.current === source) {
          stopPreview();
        }
      };
      setPlayingPreview(true);
      source.start();
    } catch (e) {
      stopPreview();
      message.error(apiMessage(e));
    } finally {
      setPreviewing(false);
    }
  };

  const provider = form?.provider === "qwen" ? "qwen" : "gemini";
  const models = modelsFor(provider);
  const voices = form ? voicesFor(provider, form.model) : VOICES_GEMINI;

  return (
    <div className="ui-card group relative overflow-hidden p-8 lg:col-span-2">
      <CardDecor />
      <div className="relative z-10 mb-6 flex flex-col gap-4 sm:flex-row sm:items-center sm:justify-between">
        <div className="flex items-center gap-3">
          <CardIcon>
            <BotRegular className="text-[24px]" />
          </CardIcon>
          <CardTitle
            title={t("AI 接听助手")}
            subtitle={t("来电超时未接时由 AI 语音模型自动接听，问清来意后生成通话小结并推送")}
          />
        </div>
        {form ? (
          <div className="flex items-center gap-3">
            <Switch checked={form.enabled} onChange={(enabled) => set({ enabled })} />
            <span className="text-sm font-medium text-gray-700 dark:text-gray-200">{t("自动接听来电")}</span>
          </div>
        ) : null}
      </div>

      {loading || !form || !data ? (
        <div className="py-6 text-sm text-gray-500">{t("正在加载配置…")}</div>
      ) : (
        <div className="relative z-10 space-y-5">
          {data.problem ? (
            <div className="rounded-xl border border-amber-200 bg-amber-50/80 px-4 py-3 text-xs text-amber-800 dark:border-amber-500/30 dark:bg-amber-500/10 dark:text-amber-200">
              {data.problem}
            </div>
          ) : null}

          <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
            <div className="space-y-1.5">
              <label className="text-xs font-semibold text-gray-600 dark:text-gray-300">{t("响铃多久后接听")}</label>
              <Select
                value={String(form.ringDelaySec)}
                onChange={(val) => set({ ringDelaySec: Number(val) })}
                options={[...new Set([0, 5, 10, 15, 20, 30, form.ringDelaySec])]
                  .sort((a, b) => a - b)
                  .map((s) => ({ value: String(s), label: s === 0 ? "立即接听" : `${s} 秒` }))}
              />
            </div>
            <div className="space-y-1.5">
              <label className="text-xs font-semibold text-gray-600 dark:text-gray-300">{t("AI 声音")}</label>
              <div className="flex items-center gap-2">
                <div className="min-w-0 flex-1">
                  <Select
                    value={form.voice}
                    onChange={(voice) => {
                      stopPreview();
                      set({ voice });
                    }}
                    options={[
                      ...voices.map((v) => ({ value: v.id, label: v.name })),
                      ...(!voices.some((v) => v.id === form.voice) ? [{ value: form.voice, label: form.voice }] : []),
                    ]}
                  />
                </div>
                <Button
                  size="default"
                  variant="default"
                  loading={previewing}
                  icon={playingPreview ? <StopRegular /> : <PlayRegular />}
                  onClick={() => void onPreviewVoice()}
                  title={playingPreview ? t("停止试听") : t("试听当前声音与开场白")}
                  className="shrink-0"
                >
                  {playingPreview ? t("停止") : t("试听")}
                </Button>
              </div>
            </div>
            <div className="space-y-1.5">
              <label className="text-xs font-semibold text-gray-600 dark:text-gray-300">{t("语速（本机变速）")}</label>
              <Select
                value={String(form.speechRate)}
                onChange={(val) => set({ speechRate: Number(val) })}
                options={[...new Set([1, 1.1, 1.2, 1.3, form.speechRate])]
                  .sort((a, b) => a - b)
                  .map((r) => ({ value: String(r), label: r === 1 ? "原速" : `${r} 倍` }))}
              />
            </div>
          </div>

          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <div className="space-y-1.5">
              <label className="text-xs font-semibold text-gray-600 dark:text-gray-300">{t("怎么称呼你")}</label>
              <Input
                value={form.ownerName}
                maxLength={20}
                onChange={(e) => set({ ownerName: e.target.value })}
                placeholder="例如 张先生、王姐（留空不提名字）"
              />
            </div>
            <div className="space-y-1.5">
              <label className="text-xs font-semibold text-gray-600 dark:text-gray-300">{t("说话风格")}</label>
              <Select
                value={form.style}
                onChange={(val) => set({ style: val as CallAssistantSettings["style"] })}
                options={[
                  { value: "warm", label: "亲切随和" },
                  { value: "formal", label: "礼貌正式" },
                  { value: "brief", label: "简洁直接" },
                ]}
              />
            </div>
          </div>

          <div className="space-y-1.5">
            <label className="text-xs font-semibold text-gray-600 dark:text-gray-300">{t("开场白")}</label>
            <Input
              value={form.greeting}
              maxLength={200}
              onChange={(e) => set({ greeting: e.target.value })}
              placeholder="喂，您好，请问是哪位呀？"
            />
          </div>

          <div className="flex items-center justify-between gap-4 rounded-xl bg-gray-50/80 px-4 py-3 dark:bg-white/[0.04]">
            <div>
              <div className="text-sm font-medium text-gray-800 dark:text-gray-100">{t("接通后主动说明自己是 AI")}</div>
              <div className="text-xs text-gray-500 dark:text-gray-400">
                {t("部分地区法规要求 AI 通话主动表明身份；关闭时仅在对方认真追问时如实回答")}
              </div>
            </div>
            <Switch checked={form.discloseAi} onChange={(discloseAi) => set({ discloseAi })} />
          </div>

          <div className="space-y-1.5">
            <label className="text-xs font-semibold text-gray-600 dark:text-gray-300">{t("补充说明（可选）")}</label>
            <textarea
              rows={3}
              maxLength={2000}
              value={form.instructions}
              onChange={(e) => set({ instructions: e.target.value })}
              placeholder="告诉 AI 怎么应对常见来电，例如：快递外卖请放门口；工作的事请发邮件。请勿填写住址、证件号等隐私信息。"
              className="w-full rounded-xl border border-gray-200 bg-white px-3.5 py-2.5 text-sm text-gray-800 outline-none transition focus:border-indigo-400 focus:ring-2 focus:ring-indigo-500/20 dark:border-white/10 dark:bg-white/[0.04] dark:text-gray-100"
            />
          </div>

          {/* 模型与接口 */}
          <div className="rounded-xl border border-gray-200/80 dark:border-white/10">
            <button
              type="button"
              onClick={() => setModelOpen((v) => !v)}
              className="flex w-full items-center justify-between px-4 py-3 text-left text-sm font-semibold text-gray-800 dark:text-gray-100"
            >
              <span className="flex items-center gap-2">
                <ServerRegular className="text-base text-indigo-500" />
                <span>{t("实时语音模型与接口")} · {form.model}</span>
              </span>
              {modelOpen ? <ChevronUpRegular /> : <ChevronDownRegular />}
            </button>
            {modelOpen ? (
              <div className="space-y-4 border-t border-gray-200/80 p-4 dark:border-white/10">
                <div className="space-y-1.5">
                  <label className="text-xs font-semibold text-gray-600 dark:text-gray-300">{t("实时语音服务商")}</label>
                  <Select
                    value={provider}
                    onChange={(val) => {
                      const nextProvider = val === "qwen" ? "qwen" : "gemini";
                      const nextModels = modelsFor(nextProvider);
                      const nextModel = nextModels[0].id;
                      const nextVoice = voicesFor(nextProvider, nextModel)[0].id;
                      setCustomModel(false);
                      setEndpointMode("auto");
                      set({
                        provider: nextProvider,
                        model: nextModel,
                        voice: nextVoice,
                        url: "",
                      });
                    }}
                    options={[
                      { value: "gemini", label: "Google Gemini Live（推荐，支持 gemini-4-live）" },
                      { value: "qwen", label: "阿里云百炼 Qwen Omni Realtime" },
                    ]}
                  />
                </div>

                <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
                  <div className="space-y-1.5">
                    <label className="text-xs font-semibold text-gray-600 dark:text-gray-300">{t("实时语音模型")}</label>
                    <Select
                      value={!customModel && models.some((m) => m.id === form.model) ? form.model : "_custom"}
                      onChange={(val) => {
                        if (val === "_custom") {
                          setCustomModel(true);
                          return;
                        }
                        setCustomModel(false);
                        const list = voicesFor(provider, val);
                        set({
                          model: val,
                          voice: list.some((v) => v.id === form.voice) ? form.voice : list[0].id,
                        });
                      }}
                      options={[
                        ...models.map((m) => ({ value: m.id, label: m.name })),
                        { value: "_custom", label: "自定义模型名" },
                      ]}
                    />
                  </div>
                  <div className="space-y-1.5">
                    <label className="text-xs font-semibold text-gray-600 dark:text-gray-300">{t("接口地域 / 模式")}</label>
                    <Select
                      value={provider === "gemini" && endpointMode !== "custom" ? "auto" : endpointMode}
                      onChange={(val) => {
                        const mode = val as EndpointMode;
                        setEndpointMode(mode);
                        if (mode === "auto") set({ url: "" });
                        else if (mode === "custom") {
                          set({
                            url:
                              form.url ||
                              (provider === "gemini"
                                ? "wss://generativelanguage.googleapis.com/ws/google.ai.generativelanguage.v1beta.GenerativeService.BidiGenerateContent"
                                : data.derivedEndpoint.split("?")[0]),
                          });
                        } else set({ url: buildRegionURL(workspace, mode) });
                      }}
                      options={
                        provider === "gemini"
                          ? [
                              { value: "auto", label: "Google 官方默认（generativelanguage.googleapis.com）" },
                              { value: "custom", label: "自定义 WebSocket / 反代地址" },
                            ]
                          : [
                              { value: "auto", label: "跟随短信分类（从百炼 Base URL 推导）" },
                              { value: "cn-beijing", label: "阿里云百炼 · 北京" },
                              { value: "ap-southeast-1", label: "阿里云百炼 · 新加坡" },
                              { value: "custom", label: "自定义 WebSocket 地址" },
                            ]
                      }
                    />
                  </div>
                </div>

                {customModel ? (
                  <div className="space-y-1.5">
                    <label className="text-xs font-semibold text-gray-600 dark:text-gray-300">自定义模型名称</label>
                    <Input
                      value={form.model}
                      onChange={(e) => set({ model: e.target.value.trim() })}
                      placeholder={provider === "gemini" ? "gemini-4-live" : "qwen3.8-omni-flash-realtime"}
                    />
                  </div>
                ) : null}

                {provider === "qwen" && (endpointMode === "cn-beijing" || endpointMode === "ap-southeast-1") ? (
                  <div className="space-y-1.5">
                    <label className="text-xs font-semibold text-gray-600 dark:text-gray-300">业务空间 ID (Workspace ID)</label>
                    <Input
                      value={workspace}
                      onChange={(e) => {
                        const ws = e.target.value.trim();
                        setWorkspace(ws);
                        set({ url: buildRegionURL(ws, endpointMode) });
                      }}
                      placeholder="例如 ws-abc123..."
                    />
                  </div>
                ) : null}

                {endpointMode === "custom" ? (
                  <div className="space-y-1.5">
                    <label className="text-xs font-semibold text-gray-600 dark:text-gray-300">WebSocket 接口地址</label>
                    <Input
                      value={form.url}
                      onChange={(e) => set({ url: e.target.value })}
                      placeholder={
                        provider === "gemini"
                          ? "wss://your-proxy.example.com/ws/google.ai.generativelanguage.v1beta.GenerativeService.BidiGenerateContent"
                          : "wss://dashscope.aliyuncs.com/api-ws/v1/realtime"
                      }
                    />
                  </div>
                ) : null}

                <div className="space-y-1.5">
                  <div className="flex items-center justify-between">
                    <label className="text-xs font-semibold text-gray-600 dark:text-gray-300">
                      {provider === "gemini"
                        ? "Gemini API Key（也可与“短信分类”共用）"
                        : "独立 API Key（留空则共用“短信分类”的密钥）"}
                    </label>
                    {data.hasOwnKey && apiKey === null ? (
                      <button type="button" onClick={() => setApiKey("")} className="text-xs text-rose-500 hover:underline">
                        {t("清除独立密钥")}
                      </button>
                    ) : null}
                  </div>
                  <PasswordInput
                    value={apiKey === null ? "" : apiKey}
                    onChange={(val) => setApiKey(val)}
                    placeholder={
                      apiKey === null && data.hasOwnKey
                        ? `已保存 (${data.ownKeyHint})，留空保持不变`
                        : data.hasSharedKey
                          ? "已共用短信分类的 API Key（也可单独填写）"
                          : provider === "gemini"
                            ? "AIza..."
                            : "sk-..."
                    }
                  />
                </div>
              </div>
            ) : null}
          </div>

          {/* 防刷上限、录音与适用设备 */}
          <div className="rounded-xl border border-gray-200/80 dark:border-white/10">
            <button
              type="button"
              onClick={() => setLimitsOpen((v) => !v)}
              className="flex w-full items-center justify-between px-4 py-3 text-left text-sm font-semibold text-gray-800 dark:text-gray-100"
            >
              <span className="flex items-center gap-2">
                <ShieldRegular className="text-base text-indigo-500" />
                <span>{t("防刷上限、录音与适用设备")}</span>
              </span>
              {limitsOpen ? <ChevronUpRegular /> : <ChevronDownRegular />}
            </button>
            {limitsOpen ? (
              <div className="space-y-4 border-t border-gray-200/80 p-4 dark:border-white/10">
                <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
                  <div className="space-y-1">
                    <label className="text-xs text-gray-500">每天最多接听</label>
                    <Input type="number" min={1} max={500} value={form.dailyLimit} onChange={(e) => set({ dailyLimit: Number(e.target.value) || 20 })} />
                  </div>
                  <div className="space-y-1">
                    <label className="text-xs text-gray-500">同号码每天上限</label>
                    <Input type="number" min={1} max={50} value={form.perCallerMax} onChange={(e) => set({ perCallerMax: Number(e.target.value) || 3 })} />
                  </div>
                  <div className="space-y-1">
                    <label className="text-xs text-gray-500">单通最多回复轮数</label>
                    <Input type="number" min={3} max={50} value={form.maxTurns} onChange={(e) => set({ maxTurns: Number(e.target.value) || 12 })} />
                  </div>
                  <div className="space-y-1">
                    <label className="text-xs text-gray-500">单通最长秒数</label>
                    <Input type="number" min={30} max={600} value={form.maxDurationSec} onChange={(e) => set({ maxDurationSec: Number(e.target.value) || 180 })} />
                  </div>
                </div>
                <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
                  <div className="space-y-1.5">
                    <label className="text-xs font-semibold text-gray-600 dark:text-gray-300">通话录音</label>
                    <Select
                      value={form.record}
                      onChange={(val) => set({ record: val as CallAssistantSettings["record"] })}
                      options={[
                        { value: "assistant", label: "仅录 AI 接听的通话（默认）" },
                        { value: "all", label: "录制所有通话" },
                        { value: "off", label: "不录音" },
                      ]}
                    />
                  </div>
                  <div className="space-y-1.5">
                    <label className="text-xs font-semibold text-gray-600 dark:text-gray-300">录音保留天数</label>
                    <Input type="number" min={1} max={3650} value={form.keepDays} onChange={(e) => set({ keepDays: Number(e.target.value) || 90 })} />
                  </div>
                </div>
                <NotificationDeviceScope
                  value={form.deviceIds?.length ? form.deviceIds : null}
                  devices={devices}
                  failed={devicesFailed}
                  onChange={(ids) => set({ deviceIds: ids ?? [] })}
                />
              </div>
            ) : null}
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

          <div className="flex flex-wrap justify-end gap-2 pt-1">
            <Button variant="default" loading={testing} onClick={() => void onTest()} icon={<FlashRegular />}>
              {t("测试实时语音连接")}
            </Button>
            <Button variant="primary" loading={saving} onClick={() => void onSave()} icon={<CheckmarkRegular />}>
              {t("保存 AI 接听配置")}
            </Button>
          </div>
        </div>
      )}
    </div>
  );
}
