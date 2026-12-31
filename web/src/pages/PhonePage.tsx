import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useSearchParams } from "react-router-dom";
import {
  ArrowDownLeftRegular,
  ArrowSyncRegular,
  ArrowUpRightRegular,
  BackspaceRegular,
  BotRegular,
  CallDismissRegular,
  CallRegular,
  DeleteRegular,
  HeadphonesRegular,
  MicOffRegular,
  MicRegular,
  MoreHorizontalRegular,
  PauseRegular,
  PlayRegular,
  Speaker2Regular,
} from "@fluentui/react-icons";
import {
  Avatar,
  Button,
  Card,
  Chip,
  Dropdown,
  Label,
  ListBox,
  Modal,
  Select,
  Separator,
  Tabs,
} from "@heroui/react";
import { api, apiMessage } from "../api";
import { useI18n } from "../lib/i18n";
import { PcmCallAudioBridge } from "../lib/pcmAudio";
import {
  hasNotablePeer as isNotablePeer,
  peerDisplayTag,
  peerLocationText,
} from "../lib/phonebook";
import { CompactAudioPlayer } from "../components/CompactAudioPlayer";
import { message } from "../components/ui";
import type {
  AssistantCallSummary,
  AssistantDeviceStatusItem,
  AssistantTranscriptLine,
  DeviceListItem,
  DevicesResponse,
  PhoneLookupInfo,
} from "../types";

interface NormalizedCall {
  id: string;
  number: string;
  direction: "inbound" | "outbound";
  state: "active" | "dialing" | "alerting" | "ringing" | "held";
  peerInfo?: PhoneLookupInfo;
}

interface CallRecordItem {
  id: number;
  deviceId: string;
  deviceName: string;
  localNumber: string;
  peerNumber: string;
  direction: string;
  transport: string;
  status: string;
  startedAt: number;
  endedAt: number;
  durationSeconds: number;
  recordingFile: string;
  recordingBytes: number;
  hasRecording: boolean;
  handledBy?: string;
  transcriptJson?: string;
  summaryJson?: string;
  peerInfo?: PhoneLookupInfo;
}

function parseSummaryJson(raw?: string): AssistantCallSummary | null {
  if (!raw) return null;
  try {
    return JSON.parse(raw) as AssistantCallSummary;
  } catch {
    return null;
  }
}

function parseTranscriptJson(raw?: string): AssistantTranscriptLine[] {
  if (!raw) return [];
  try {
    const arr = JSON.parse(raw);
    return Array.isArray(arr) ? arr : [];
  } catch {
    return [];
  }
}

function riskToChipColor(risk?: string): "success" | "warning" | "danger" | "default" | "accent" {
  switch (risk) {
    case "service":
    case "courier":
      return "success";
    case "virtual":
    case "international":
    case "telemarketing":
      return "warning";
    case "harass":
      return "danger";
    default:
      return "accent";
  }
}

const KEYPAD_ROWS: Array<Array<{ digit: string; sub: string }>> = [
  [
    { digit: "1", sub: " " },
    { digit: "2", sub: "ABC" },
    { digit: "3", sub: "DEF" },
  ],
  [
    { digit: "4", sub: "GHI" },
    { digit: "5", sub: "JKL" },
    { digit: "6", sub: "MNO" },
  ],
  [
    { digit: "7", sub: "PQRS" },
    { digit: "8", sub: "TUV" },
    { digit: "9", sub: "WXYZ" },
  ],
  [
    { digit: "*", sub: "" },
    { digit: "0", sub: "+" },
    { digit: "#", sub: "" },
  ],
];

const DTMF_FREQS: Record<string, [number, number]> = {
  "1": [697, 1209],
  "2": [697, 1336],
  "3": [697, 1477],
  "4": [770, 1209],
  "5": [770, 1336],
  "6": [770, 1477],
  "7": [852, 1209],
  "8": [852, 1336],
  "9": [852, 1477],
  "*": [941, 1209],
  "0": [941, 1336],
  "#": [941, 1477],
};

function playDtmfTone(digit: string) {
  const pair = DTMF_FREQS[digit];
  if (!pair) return;
  try {
    const AudioCtx =
      window.AudioContext ||
      (window as unknown as { webkitAudioContext: typeof AudioContext }).webkitAudioContext;
    const ctx = new AudioCtx();
    const osc1 = ctx.createOscillator();
    const osc2 = ctx.createOscillator();
    const gain = ctx.createGain();
    osc1.frequency.value = pair[0];
    osc2.frequency.value = pair[1];
    gain.gain.setValueAtTime(0.05, ctx.currentTime);
    gain.gain.exponentialRampToValueAtTime(0.001, ctx.currentTime + 0.11);
    osc1.connect(gain);
    osc2.connect(gain);
    gain.connect(ctx.destination);
    osc1.start();
    osc2.start();
    osc1.stop(ctx.currentTime + 0.12);
    osc2.stop(ctx.currentTime + 0.12);
    window.setTimeout(() => void ctx.close().catch(() => {}), 200);
  } catch {
    // Ignore autoplay restrictions.
  }
}

function normalizeCalls(rawCalls: Array<Record<string, unknown>> | undefined): NormalizedCall[] {
  if (!Array.isArray(rawCalls)) return [];
  const out: NormalizedCall[] = [];
  for (const item of rawCalls) {
    if (typeof item.mode === "number" && item.mode !== 0) continue;
    const rawState = item.state;
    let state: NormalizedCall["state"] | null = null;
    if (typeof rawState === "number") {
      if (rawState === 0) state = "active";
      else if (rawState === 1) state = "held";
      else if (rawState === 2) state = "dialing";
      else if (rawState === 3) state = "alerting";
      else if (rawState === 4 || rawState === 5) state = "ringing";
    } else if (typeof rawState === "string") {
      const s = rawState.toLowerCase();
      if (s === "active" || s === "connected") state = "active";
      else if (s === "dialing") state = "dialing";
      else if (s === "alerting" || s === "ringing_remote") state = "alerting";
      else if (s === "ringing" || s === "incoming") state = "ringing";
      else if (s === "held") state = "held";
    }
    if (!state) continue;
    const rawDir = item.direction;
    const direction: NormalizedCall["direction"] =
      rawDir === 1 || rawDir === "inbound" || rawDir === "incoming" ? "inbound" : "outbound";
    const number = String(item.number || item.peer || "--");
    const id = String(item.id || item.index || "active");
    const peerInfo =
      item.peerInfo && typeof item.peerInfo === "object"
        ? (item.peerInfo as PhoneLookupInfo)
        : undefined;
    out.push({ id, number, direction, state, peerInfo });
  }
  return out;
}

function buildMediaWsUrl(deviceId: string, callId: string, recordId?: number): string {
  const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
  const params = new URLSearchParams({ call_id: callId });
  if (recordId && recordId > 0) params.set("record_id", String(recordId));
  return `${proto}//${window.location.host}/api/devices/${encodeURIComponent(deviceId)}/calls/media?${params.toString()}`;
}

function formatDuration(sec: number): string {
  const m = Math.floor(sec / 60).toString().padStart(2, "0");
  const s = (sec % 60).toString().padStart(2, "0");
  return `${m}:${s}`;
}

function formatRecordDuration(sec: number, lang: string): string {
  const total = Math.max(0, Math.floor(sec));
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  if (lang === "zh") {
    if (h > 0) return m > 0 ? `${h}小时${m}分` : `${h}小时`;
    if (m > 0) return s > 0 ? `${m}分${s}秒` : `${m}分`;
    return `${s}秒`;
  }
  if (h > 0) return m > 0 ? `${h}h ${m}m` : `${h}h`;
  if (m > 0) return s > 0 ? `${m}m ${s}s` : `${m}m`;
  return `${s}s`;
}

function formatRecordTime(unixSec: number): string {
  if (!unixSec) return "--";
  const d = new Date(unixSec * 1000);
  const now = new Date();
  const sameDay =
    d.getFullYear() === now.getFullYear() &&
    d.getMonth() === now.getMonth() &&
    d.getDate() === now.getDate();
  const timeStr = d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
  if (sameDay) return timeStr;
  return `${d.getMonth() + 1}/${d.getDate()} ${timeStr}`;
}

function deviceLineInfo(d: DeviceListItem) {
  const localNumber = d.modem?.phoneNumber || d.vowifiRuntime?.localPhone || "";
  const vowifiReady = !!d.vowifiRuntime?.imsReady;
  const offline = !d.controlOnline && !vowifiReady;
  const flightBlocked = !!d.flightMode && !vowifiReady;
  const transport = vowifiReady ? "vowifi" : "cellular";
  const ready = !offline && !flightBlocked;
  const label = d.name || d.id;
  const carrier = d.modem?.operator || d.vowifiRuntime?.carrierProfile || "";
  return { localNumber, vowifiReady, offline, flightBlocked, transport, ready, label, carrier };
}

function LinePicker({
  devices,
  selectedId,
  onSelect,
  disabled,
  compact = false,
}: {
  devices: DeviceListItem[];
  selectedId: string;
  onSelect: (id: string) => void;
  disabled?: boolean;
  compact?: boolean;
}) {
  const { t } = useI18n();
  const current = devices.find((d) => d.id === selectedId);
  const currentInfo = current ? deviceLineInfo(current) : null;

  return (
    <Select
      value={selectedId || null}
      onChange={(next) => {
        if (next !== null && !Array.isArray(next)) onSelect(String(next));
      }}
      isDisabled={disabled || devices.length === 0}
      placeholder={t("选择线路")}
      aria-label={t("选择线路")}
      className={compact ? "w-fit max-w-[calc(100vw-2rem)]" : "mx-auto w-full max-w-[300px]"}
    >
      <Select.Trigger
        className={
          compact
            ? "h-9 min-h-9 items-center rounded-full border border-default/60 bg-surface ps-3 pe-8 text-xs shadow-xs"
            : "h-10 min-h-10 items-center rounded-full border border-default/60 bg-surface ps-3.5 pe-9 text-sm shadow-xs"
        }
      >
        <Select.Value className="flex min-w-0 flex-1 items-center gap-1.5 truncate">
          {currentInfo ? (
            <>
              <span
                className={`h-2 w-2 shrink-0 rounded-full ${currentInfo.ready ? "bg-success" : "bg-default-400"}`}
              />
              <span className="truncate font-medium">{currentInfo.label}</span>
              {currentInfo.localNumber ? (
                <span className="shrink-0 text-xs text-muted tabular-nums">
                  {currentInfo.localNumber}
                </span>
              ) : null}
            </>
          ) : (
            <span className="text-muted">{t("选择线路")}</span>
          )}
        </Select.Value>
        <Select.Indicator />
      </Select.Trigger>
      <Select.Popover className="z-[3100] min-w-[240px] max-w-[calc(100vw-1rem)]">
        <ListBox>
          {devices.map((d) => {
            const info = deviceLineInfo(d);
            const statusText = info.offline
              ? t("离线")
              : info.flightBlocked
                ? t("飞行")
                : info.vowifiReady
                  ? "VoWiFi"
                  : "VoLTE";
            return (
              <ListBox.Item
                key={d.id}
                id={d.id}
                textValue={`${info.label} ${info.localNumber} ${statusText}`}
              >
                <div className="flex w-full min-w-0 items-center justify-between gap-2">
                  <div className="flex min-w-0 items-center gap-2">
                    <span
                      className={`h-2 w-2 shrink-0 rounded-full ${info.ready ? "bg-success" : "bg-default-400"}`}
                    />
                    <div className="min-w-0">
                      <div className="truncate text-sm font-medium">{info.label}</div>
                      {info.localNumber ? (
                        <div className="truncate text-xs text-muted tabular-nums">
                          {info.localNumber}
                        </div>
                      ) : null}
                    </div>
                  </div>
                  <Chip size="sm" variant="soft" color={info.ready ? "success" : "default"}>
                    <Chip.Label className="text-[10px]">{statusText}</Chip.Label>
                  </Chip>
                </div>
                <ListBox.ItemIndicator />
              </ListBox.Item>
            );
          })}
        </ListBox>
      </Select.Popover>
    </Select>
  );
}

export default function PhonePage() {
  const { t, lang } = useI18n();
  const [searchParams, setSearchParams] = useSearchParams();
  const mobileTab: "dialer" | "history" = searchParams.get("tab") === "history" ? "history" : "dialer";
  const setMobileTab = useCallback(
    (tab: "dialer" | "history") => {
      setSearchParams(
        (prev) => {
          const next = new URLSearchParams(prev);
          if (tab === "history") next.set("tab", "history");
          else next.delete("tab");
          return next;
        },
        { replace: true },
      );
    },
    [setSearchParams],
  );
  const [devices, setDevices] = useState<DeviceListItem[]>([]);
  const [selectedDeviceId, setSelectedDeviceId] = useState<string>("");
  const [dialNumber, setDialNumber] = useState("");
  const [calls, setCalls] = useState<NormalizedCall[]>([]);
  const [busy, setBusy] = useState(false);
  const [audioConnected, setAudioConnected] = useState(false);
  const [muted, setMuted] = useState(false);
  const [elapsedSec, setElapsedSec] = useState(0);
  const [records, setRecords] = useState<CallRecordItem[]>([]);
  const [recordsLoading, setRecordsLoading] = useState(false);
  const [filter, setFilter] = useState<"all" | "outbound" | "inbound" | "recording" | "assistant">("all");
  const [inCallKeypadOpen, setInCallKeypadOpen] = useState(false);
  const [dtmfHistory, setDtmfHistory] = useState("");
  const [assistantStatuses, setAssistantStatuses] = useState<AssistantDeviceStatusItem[]>([]);
  const [nowMs, setNowMs] = useState(() => Date.now());
  const [listening, setListening] = useState(false);
  const [detailRecord, setDetailRecord] = useState<CallRecordItem | null>(null);
  const [expandedAudioId, setExpandedAudioId] = useState<number | null>(null);
  const [recheckingPeer, setRecheckingPeer] = useState(false);

  const bridgeRef = useRef<PcmCallAudioBridge | null>(null);
  const activeRecordIdRef = useRef<number>(0);
  const listenWsRef = useRef<WebSocket | null>(null);
  const listenAudioCtxRef = useRef<AudioContext | null>(null);
  const listenNextTimeRef = useRef<number>(0);

  const selectedDevice = useMemo(
    () => devices.find((d) => d.id === selectedDeviceId) || devices[0] || null,
    [devices, selectedDeviceId],
  );
  const selectedLine = selectedDevice ? deviceLineInfo(selectedDevice) : null;
  const activeCall = calls[0] ?? null;
  const selectedAssistant = useMemo(
    () => (selectedDevice ? assistantStatuses.find((a) => a.deviceId === selectedDevice.id) ?? null : null),
    [assistantStatuses, selectedDevice],
  );
  const countdownSec = useMemo(() => {
    if (!selectedAssistant?.answerAt || selectedAssistant.active) return null;
    const ms = new Date(selectedAssistant.answerAt).getTime() - nowMs;
    return ms > 0 ? Math.ceil(ms / 1000) : 0;
  }, [selectedAssistant?.answerAt, selectedAssistant?.active, nowMs]);

  const loadDevices = useCallback(async () => {
    try {
      const res = await api<DevicesResponse>("/devices");
      const list = Array.isArray(res.devices) ? res.devices : [];
      setDevices(list);
      setSelectedDeviceId((prev) => {
        if (prev && list.some((d) => d.id === prev)) return prev;
        const firstReady = list.find((d) => deviceLineInfo(d).ready);
        return (firstReady || list[0])?.id || "";
      });
    } catch {
      // Ignore silent refresh error.
    }
  }, []);

  const loadRecords = useCallback(async () => {
    setRecordsLoading(true);
    try {
      const res = await api<{ records?: CallRecordItem[] }>("/call-records?limit=100");
      setRecords(Array.isArray(res.records) ? res.records : []);
    } catch {
      // Ignore load error.
    } finally {
      setRecordsLoading(false);
    }
  }, []);

  const stopListen = useCallback(() => {
    if (listenWsRef.current) {
      listenWsRef.current.close();
      listenWsRef.current = null;
    }
    if (listenAudioCtxRef.current) {
      void listenAudioCtxRef.current.close().catch(() => {});
      listenAudioCtxRef.current = null;
    }
    listenNextTimeRef.current = 0;
    setListening(false);
  }, []);

  const startListen = useCallback(
    async (deviceId: string) => {
      if (listenWsRef.current) {
        stopListen();
        return;
      }
      const AudioCtx =
        window.AudioContext ||
        (window as unknown as { webkitAudioContext: typeof AudioContext }).webkitAudioContext;
      const ctx = new AudioCtx({ sampleRate: 8000 });
      if (ctx.state === "suspended") await ctx.resume();
      listenAudioCtxRef.current = ctx;
      listenNextTimeRef.current = ctx.currentTime + 0.05;

      const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
      const ws = new WebSocket(
        `${proto}//${window.location.host}/api/devices/${encodeURIComponent(deviceId)}/calls/assistant/listen`,
      );
      ws.binaryType = "arraybuffer";
      ws.onopen = () => setListening(true);
      ws.onmessage = (ev) => {
        if (!(ev.data instanceof ArrayBuffer) || !listenAudioCtxRef.current) return;
        const view = new DataView(ev.data);
        const count = Math.floor(ev.data.byteLength / 2);
        if (count === 0) return;
        const audioCtx = listenAudioCtxRef.current;
        const buf = audioCtx.createBuffer(1, count, 8000);
        const chan = buf.getChannelData(0);
        for (let i = 0; i < count; i++) {
          chan[i] = view.getInt16(i * 2, true) / 32768;
        }
        const src = audioCtx.createBufferSource();
        src.buffer = buf;
        src.connect(audioCtx.destination);
        const now = audioCtx.currentTime;
        if (listenNextTimeRef.current < now || listenNextTimeRef.current > now + 0.5) {
          listenNextTimeRef.current = now + 0.04;
        }
        const startAt = listenNextTimeRef.current;
        src.start(startAt);
        listenNextTimeRef.current = startAt + count / 8000;
      };
      ws.onerror = () => stopListen();
      ws.onclose = () => stopListen();
      listenWsRef.current = ws;
    },
    [stopListen],
  );

  useEffect(() => {
    const fetchAssistant = () => {
      void api<{ items?: AssistantDeviceStatusItem[] }>("/assistant/status")
        .then((res) => setAssistantStatuses(Array.isArray(res.items) ? res.items : []))
        .catch(() => {});
    };
    fetchAssistant();
    const hasActiveOrPending = assistantStatuses.some((a) => a.active || a.answerAt);
    const timer = window.setInterval(fetchAssistant, hasActiveOrPending ? 800 : 2500);
    return () => window.clearInterval(timer);
  }, [assistantStatuses.length]);

  useEffect(() => {
    if (!selectedAssistant?.answerAt) return;
    const timer = window.setInterval(() => setNowMs(Date.now()), 500);
    return () => window.clearInterval(timer);
  }, [selectedAssistant?.answerAt]);

  useEffect(() => {
    if (!selectedAssistant?.active && listening) {
      stopListen();
    }
  }, [selectedAssistant?.active, listening, stopListen]);

  useEffect(() => () => stopListen(), [stopListen]);

  useEffect(() => {
    void loadDevices();
    void loadRecords();
    const timer = window.setInterval(() => void loadDevices(), 8000);
    return () => window.clearInterval(timer);
  }, [loadDevices, loadRecords]);

  const stopAudio = useCallback(() => {
    if (bridgeRef.current) {
      bridgeRef.current.stop();
      bridgeRef.current = null;
    }
    setAudioConnected(false);
  }, []);

  const startAudio = useCallback(
    async (deviceId: string, callId: string, recordId?: number) => {
      if (!deviceId) return;
      if (bridgeRef.current?.isConnected()) return;
      const bridge = new PcmCallAudioBridge({
        onStateChange: (connected) => {
          setAudioConnected(connected);
          if (!connected) {
            window.setTimeout(() => void loadRecords(), 600);
          }
        },
        onError: (msg) => message.warning(msg),
      });
      bridge.setMuted(muted);
      bridgeRef.current = bridge;
      try {
        await bridge.start(buildMediaWsUrl(deviceId, callId || "cellular", recordId));
      } catch (err) {
        stopAudio();
        message.error(err instanceof Error ? err.message : t("无法开启网页语音通道"));
      }
    },
    [loadRecords, muted, stopAudio, t],
  );

  const handleAssistantAction = useCallback(
    async (action: "answer" | "skip" | "takeover") => {
      if (!selectedDevice) return;
      setBusy(true);
      try {
        await api(`/devices/${encodeURIComponent(selectedDevice.id)}/calls/assistant/${action}`, {
          method: "POST",
          body: {},
        });
        if (action === "takeover") {
          stopListen();
          if (activeCall) {
            await startAudio(selectedDevice.id, activeCall.id, activeRecordIdRef.current);
          }
          message.success(t("已接管通话"));
        } else if (action === "answer") {
          message.info(t("AI 正在接听"));
        }
      } catch (e) {
        message.error(apiMessage(e));
      } finally {
        setBusy(false);
      }
    },
    [activeCall, selectedDevice, startAudio, stopListen, t],
  );

  const fetchCalls = useCallback(async () => {
    if (!selectedDevice || !selectedLine?.ready) {
      setCalls([]);
      return;
    }
    try {
      const res = await api<{ calls?: Array<Record<string, unknown>> }>(
        `/devices/${encodeURIComponent(selectedDevice.id)}/calls`,
      );
      const nextCalls = normalizeCalls(res.calls);
      setCalls(nextCalls);
      if (nextCalls.length === 0 && bridgeRef.current) {
        stopAudio();
        activeRecordIdRef.current = 0;
        void loadRecords();
      }
    } catch {
      // Ignore transient poll errors.
    }
  }, [loadRecords, selectedDevice, selectedLine?.ready, stopAudio]);

  useEffect(() => {
    void fetchCalls();
    if (!selectedDevice || !selectedLine?.ready) return;
    const timer = window.setInterval(() => void fetchCalls(), 2000);
    return () => window.clearInterval(timer);
  }, [fetchCalls, selectedDevice, selectedLine?.ready]);

  useEffect(() => {
    if (activeCall?.state === "active") {
      const timer = window.setInterval(() => setElapsedSec((prev) => prev + 1), 1000);
      return () => window.clearInterval(timer);
    }
    setElapsedSec(0);
  }, [activeCall?.state, activeCall?.id]);

  useEffect(() => {
    if (!activeCall) {
      setInCallKeypadOpen(false);
      setDtmfHistory("");
    }
  }, [activeCall]);

  useEffect(() => () => stopAudio(), [stopAudio]);

  const handleDial = async (targetNumber?: string) => {
    const num = (targetNumber ?? dialNumber).trim();
    if (!selectedDevice) {
      message.warning(t("请先选择拨号线路"));
      return;
    }
    if (!selectedLine?.ready) {
      message.warning(t("当前线路未就绪（离线或处于飞行模式）"));
      return;
    }
    if (!num) {
      message.warning(t("请输入要拨打的号码"));
      return;
    }
    setBusy(true);
    try {
      const res = await api<{ call_id?: string; callId?: string; record_id?: number; recordId?: number }>(
        `/devices/${encodeURIComponent(selectedDevice.id)}/calls/dial`,
        { method: "POST", body: { number: num } },
      );
      const recordId = res?.recordId ?? res?.record_id ?? 0;
      const callId = res?.callId ?? res?.call_id ?? "cellular";
      activeRecordIdRef.current = recordId;
      await startAudio(selectedDevice.id, callId, recordId);
      await fetchCalls();
      void loadRecords();
    } catch (err) {
      message.error(err instanceof Error ? err.message : t("拨号失败"));
    } finally {
      setBusy(false);
    }
  };

  const handleAnswer = async () => {
    if (!selectedDevice) return;
    setBusy(true);
    try {
      const res = await api<{ record_id?: number; recordId?: number }>(
        `/devices/${encodeURIComponent(selectedDevice.id)}/calls/answer`,
        {
          method: "POST",
          body: { call_id: activeCall?.id || "", number: activeCall?.number || "" },
        },
      );
      const recordId = res?.recordId ?? res?.record_id ?? 0;
      activeRecordIdRef.current = recordId;
      await startAudio(selectedDevice.id, activeCall?.id || "cellular", recordId);
      await fetchCalls();
      void loadRecords();
    } catch (err) {
      message.error(err instanceof Error ? err.message : t("接听失败"));
    } finally {
      setBusy(false);
    }
  };

  const handleHangup = async () => {
    if (!selectedDevice) return;
    setBusy(true);
    stopAudio();
    try {
      await api(`/devices/${encodeURIComponent(selectedDevice.id)}/calls/hangup`, {
        method: "POST",
        body: { call_id: activeCall?.id || "" },
      });
      activeRecordIdRef.current = 0;
      await fetchCalls();
      window.setTimeout(() => void loadRecords(), 400);
    } catch (err) {
      message.error(err instanceof Error ? err.message : t("挂断失败"));
    } finally {
      setBusy(false);
    }
  };

  const handleDeleteRecord = async (id: number) => {
    try {
      await api(`/call-records/${id}`, { method: "DELETE" });
      setRecords((prev) => prev.filter((r) => r.id !== id));
    } catch (err) {
      message.error(err instanceof Error ? err.message : t("删除失败"));
    }
  };

  const toggleMute = () => {
    const next = !muted;
    setMuted(next);
    bridgeRef.current?.setMuted(next);
  };

  const pressDigit = (digit: string) => {
    playDtmfTone(digit);
    setDialNumber((prev) => prev + digit);
  };

  const handleInCallDtmf = (digit: string) => {
    playDtmfTone(digit);
    setDtmfHistory((prev) => prev + digit);
    bridgeRef.current?.sendDtmf(digit);
    if (selectedDevice) {
      void api(`/devices/${encodeURIComponent(selectedDevice.id)}/calls/dtmf`, {
        method: "POST",
        body: { digit },
      }).catch(() => {});
    }
  };

  const filteredRecords = useMemo(() => {
    return records.filter((r) => {
      if (filter === "outbound") return r.direction === "outbound";
      if (filter === "inbound") return r.direction === "inbound";
      if (filter === "recording") return r.hasRecording;
      if (filter === "assistant") return r.handledBy === "assistant";
      return true;
    });
  }, [records, filter]);

  const dialKeyClass =
    "h-[min(24.5vw,11.8dvh,108px)] w-[min(24.5vw,11.8dvh,108px)] sm:h-[90px] sm:w-[90px] flex-col gap-0 rounded-full p-0 text-foreground select-none bg-default/55 hover:bg-default/80 active:scale-95";
  const roundActionClass =
    "h-[min(24.5vw,11.8dvh,108px)] w-[min(24.5vw,11.8dvh,108px)] sm:h-[90px] sm:w-[90px] rounded-full p-0 active:scale-95";

  return (
    <div className="mx-auto flex min-h-0 w-full max-w-[1160px] flex-1 flex-col gap-2.5 overflow-visible lg:block lg:h-auto lg:flex-none lg:space-y-4">
      {/* 移动端顶部：仅在拨号盘视图居中显示简洁线路选择器（键盘/最近已移至浮动底部栏） */}
      {mobileTab === "dialer" && !activeCall ? (
        <div className="flex shrink-0 items-center justify-center pt-1 lg:hidden">
          <LinePicker
            devices={devices}
            selectedId={selectedDevice?.id || ""}
            onSelect={setSelectedDeviceId}
            compact
          />
        </div>
      ) : null}

      {/* 主体双栏工作区 */}
      <div className="grid min-h-0 flex-1 grid-cols-1 gap-4 lg:grid-cols-[400px_minmax(0,1fr)]">
        {/* 左侧：手机端无边框满屏拨号盘，桌面端 HeroUI Card */}
        <Card
          className={`min-h-0 flex-1 justify-between overflow-visible rounded-none border-0 bg-transparent px-0 py-1 shadow-none backdrop-blur-none lg:flex-none lg:overflow-hidden lg:rounded-3xl lg:border lg:border-default/40 lg:bg-surface/90 lg:p-6 lg:shadow-sm lg:backdrop-blur-xl ${
            mobileTab === "history" ? "hidden lg:flex" : "flex"
          }`}
        >
          {!activeCall ? (
            <div className="hidden lg:block">
              <LinePicker
                devices={devices}
                selectedId={selectedDevice?.id || ""}
                onSelect={setSelectedDeviceId}
              />
            </div>
          ) : null}

          {selectedAssistant?.active ? (
            <div className="flex h-full min-h-0 flex-col justify-between gap-4 py-1 lg:min-h-[470px]">
              <div className="space-y-2 text-center">
                <Chip color="accent" variant="soft" size="sm">
                  <BotRegular className="text-sm" />
                  <Chip.Label>
                    {selectedAssistant.phase === "ending"
                      ? t("AI 正在道别")
                      : selectedAssistant.phase === "talking"
                        ? t("AI 正在通话")
                        : t("AI 正在连接")}
                  </Chip.Label>
                </Chip>
                {(selectedAssistant.peerInfo || activeCall?.peerInfo)?.avatarUrl ? (
                  <div className="flex justify-center pt-1">
                    <Avatar size="lg">
                      <Avatar.Image
                        src={(selectedAssistant.peerInfo || activeCall?.peerInfo)?.avatarUrl}
                        alt={(selectedAssistant.peerInfo || activeCall?.peerInfo)?.name || selectedAssistant.number}
                      />
                      <Avatar.Fallback>AI</Avatar.Fallback>
                    </Avatar>
                  </div>
                ) : null}
                <div className="text-2xl font-semibold tracking-tight tabular-nums">
                  {selectedAssistant.number || activeCall?.number || t("未知号码")}
                </div>
                {peerDisplayTag(selectedAssistant.peerInfo || activeCall?.peerInfo) ? (
                  <div>
                    <Chip
                      size="sm"
                      variant="soft"
                      color={riskToChipColor((selectedAssistant.peerInfo || activeCall?.peerInfo)?.risk)}
                    >
                      <Chip.Label>
                        {peerDisplayTag(selectedAssistant.peerInfo || activeCall?.peerInfo)}
                      </Chip.Label>
                    </Chip>
                  </div>
                ) : null}
                {selectedAssistant.error ? (
                  <Chip color="warning" variant="soft" size="sm">
                    <Chip.Label>{selectedAssistant.error}</Chip.Label>
                  </Chip>
                ) : null}
              </div>

              <Card
                variant="secondary"
                className="min-h-0 flex-1 overflow-y-auto rounded-2xl p-3"
              >
                <div className="flex h-full flex-col gap-2">
                  {(selectedAssistant.lines ?? []).length === 0 ? (
                    <div className="flex flex-1 items-center justify-center text-xs text-muted">
                      {t("等待对方或 AI 开口…")}
                    </div>
                  ) : (
                    (selectedAssistant.lines ?? []).map((line, i) => (
                      <div key={i} className={`flex ${line.role === "assistant" ? "justify-end" : "justify-start"}`}>
                        <div
                          className={`max-w-[85%] rounded-2xl px-3 py-2 text-xs leading-relaxed ${
                            line.role === "assistant"
                              ? "bg-accent text-accent-foreground"
                              : "bg-surface text-foreground shadow-xs"
                          }`}
                        >
                          {line.text}
                        </div>
                      </div>
                    ))
                  )}
                </div>
              </Card>

              <div className="flex items-center justify-center gap-3">
                <Button
                  variant={listening ? "primary" : "secondary"}
                  onPress={() => selectedDevice && void startListen(selectedDevice.id)}
                  className="rounded-2xl"
                >
                  <HeadphonesRegular className="text-lg" />
                  <span>{listening ? t("停止旁听") : t("旁听")}</span>
                </Button>
                <Button
                  isDisabled={busy}
                  onPress={() => void handleAssistantAction("takeover")}
                  className="rounded-2xl bg-[#34C759] text-white hover:brightness-105"
                >
                  <CallRegular className="text-lg" />
                  <span>{t("我来接")}</span>
                </Button>
                <Button
                  variant="danger"
                  isDisabled={busy}
                  onPress={() => void handleHangup()}
                  className="rounded-2xl"
                >
                  <CallDismissRegular className="text-lg" />
                  <span>{t("挂断")}</span>
                </Button>
              </div>
            </div>
          ) : activeCall ? (
            inCallKeypadOpen ? (
              <div className="flex flex-col items-center justify-center lg:mt-4">
                <div className="mb-4 text-center sm:mb-6">
                  <div className="min-h-[32px] text-2xl font-medium tracking-tight tabular-nums">
                    {dtmfHistory || activeCall.number}
                  </div>
                  <div className="mt-0.5 text-xs text-muted tabular-nums">
                    {activeCall.state === "active" ? formatDuration(elapsedSec) : t("通话中")}
                  </div>
                </div>

                <div className="grid grid-cols-3 gap-x-[clamp(16px,5.8vw,28px)] gap-y-[clamp(14px,2.2dvh,24px)] sm:gap-x-6 sm:gap-y-4">
                  {KEYPAD_ROWS.flat().map((k) => (
                    <Button
                      key={k.digit}
                      variant="tertiary"
                      onPress={() => handleInCallDtmf(k.digit)}
                      className={dialKeyClass}
                    >
                      <span className={`text-[40px] font-normal leading-none tabular-nums sm:text-[38px] ${k.digit === "*" ? "translate-y-[6px]" : ""}`}>
                        {k.digit}
                      </span>
                      {k.sub ? (
                        <span className="mt-1 text-[11px] font-semibold tracking-[0.16em] text-muted">
                          {k.sub}
                        </span>
                      ) : null}
                    </Button>
                  ))}
                </div>

                <div className="mt-[clamp(14px,2.2dvh,24px)] grid w-fit grid-cols-3 items-center justify-items-center gap-x-[clamp(16px,5.8vw,28px)] sm:mt-5 sm:gap-x-6">
                  <div className="h-[min(24.5vw,11.8dvh,108px)] w-[min(24.5vw,11.8dvh,108px)] sm:h-[90px] sm:w-[90px]" />
                  <Button
                    isIconOnly
                    variant="danger"
                    isDisabled={busy}
                    onPress={() => void handleHangup()}
                    aria-label={t("挂断")}
                    className={`${roundActionClass} bg-[#FF3B30] text-white shadow-[0_8px_22px_rgba(255,59,48,0.28)]`}
                  >
                    <CallDismissRegular className="!h-10 !w-10" />
                  </Button>
                  <Button
                    variant="ghost"
                    onPress={() => setInCallKeypadOpen(false)}
                    className={`${roundActionClass} text-sm font-medium text-muted`}
                  >
                    {t("隐藏")}
                  </Button>
                </div>
              </div>
            ) : (
              <div className="flex h-full min-h-0 flex-col items-center justify-between py-4 text-center lg:min-h-[470px] lg:py-6">
                <div className="space-y-2">
                  {selectedLine ? (
                    <Chip size="sm" variant="soft" color="success">
                      <span className="h-1.5 w-1.5 rounded-full bg-success" />
                      <Chip.Label>
                        {selectedLine.label} · {selectedLine.vowifiReady ? "VoWiFi" : "VoLTE"}
                      </Chip.Label>
                    </Chip>
                  ) : null}
                  {activeCall.peerInfo?.avatarUrl ? (
                    <div className="flex justify-center pt-1">
                      <Avatar size="lg">
                        <Avatar.Image
                          src={activeCall.peerInfo.avatarUrl}
                          alt={activeCall.peerInfo.name || activeCall.number}
                        />
                        <Avatar.Fallback>{activeCall.number.slice(-2)}</Avatar.Fallback>
                      </Avatar>
                    </div>
                  ) : null}
                  <div className="text-3xl font-semibold tracking-tight tabular-nums sm:text-4xl">
                    {activeCall.number}
                  </div>
                  {peerDisplayTag(activeCall.peerInfo) ? (
                    <div>
                      <Chip size="sm" variant="soft" color={riskToChipColor(activeCall.peerInfo?.risk)}>
                        <Chip.Label>{peerDisplayTag(activeCall.peerInfo)}</Chip.Label>
                      </Chip>
                    </div>
                  ) : null}
                  <div className="text-base text-muted tabular-nums">
                    {activeCall.state === "ringing"
                      ? t("来电")
                      : activeCall.state === "dialing"
                        ? t("正在呼叫...")
                        : activeCall.state === "alerting"
                          ? t("对方响铃中...")
                          : formatDuration(elapsedSec)}
                  </div>
                  {activeCall.state === "ringing" ? (
                    <div className="flex flex-col items-center gap-2 pt-1">
                      {countdownSec !== null ? (
                        <Chip size="sm" variant="soft" color="accent">
                          <BotRegular />
                          <Chip.Label>
                            {countdownSec > 0 ? `AI 将在 ${countdownSec} 秒后接听` : "AI 正在准备接听…"}
                          </Chip.Label>
                        </Chip>
                      ) : null}
                      <div className="flex items-center gap-2">
                        <Button
                          size="sm"
                          variant="secondary"
                          isDisabled={busy}
                          onPress={() => void handleAssistantAction("answer")}
                        >
                          {countdownSec !== null ? t("现在交给 AI") : t("交给 AI")}
                        </Button>
                        {countdownSec !== null ? (
                          <Button
                            size="sm"
                            variant="tertiary"
                            onPress={() => void handleAssistantAction("skip")}
                          >
                            {t("不用 AI")}
                          </Button>
                        ) : null}
                      </div>
                    </div>
                  ) : null}
                  {audioConnected ? (
                    <div className="pt-1">
                      <Chip size="sm" variant="soft" color="danger">
                        <span className="h-2 w-2 animate-pulse rounded-full bg-danger" />
                        <Chip.Label>{t("自动录音中")}</Chip.Label>
                      </Chip>
                    </div>
                  ) : null}
                </div>

                <div className="flex items-center justify-center gap-6 sm:gap-10">
                  {activeCall.state === "active" || audioConnected ? (
                    <div className="flex flex-col items-center gap-2">
                      <Button
                        isIconOnly
                        variant={muted ? "primary" : "tertiary"}
                        onPress={toggleMute}
                        aria-label={muted ? t("取消静音") : t("静音")}
                        className="h-16 w-16 rounded-full"
                      >
                        {muted ? <MicOffRegular className="!h-7 !w-7" /> : <MicRegular className="!h-7 !w-7" />}
                      </Button>
                      <span className="text-xs font-medium text-muted">
                        {muted ? t("已静音") : t("静音")}
                      </span>
                    </div>
                  ) : null}

                  {activeCall.state !== "ringing" ? (
                    <div className="flex flex-col items-center gap-2">
                      <Button
                        isIconOnly
                        variant="tertiary"
                        onPress={() => setInCallKeypadOpen(true)}
                        aria-label={t("拨号键盘")}
                        className="h-16 w-16 rounded-full"
                      >
                        <svg className="h-6 w-6 fill-current" viewBox="0 0 24 24" aria-hidden="true">
                          <circle cx="6" cy="5" r="1.8" />
                          <circle cx="12" cy="5" r="1.8" />
                          <circle cx="18" cy="5" r="1.8" />
                          <circle cx="6" cy="11" r="1.8" />
                          <circle cx="12" cy="11" r="1.8" />
                          <circle cx="18" cy="11" r="1.8" />
                          <circle cx="6" cy="17" r="1.8" />
                          <circle cx="12" cy="17" r="1.8" />
                          <circle cx="18" cy="17" r="1.8" />
                        </svg>
                      </Button>
                      <span className="text-xs font-medium text-muted">{t("拨号键盘")}</span>
                    </div>
                  ) : null}

                  {activeCall.state === "active" && !audioConnected && selectedDevice ? (
                    <div className="flex flex-col items-center gap-2">
                      <Button
                        isIconOnly
                        variant="tertiary"
                        onPress={() => void startAudio(selectedDevice.id, activeCall.id, activeRecordIdRef.current)}
                        aria-label={t("语音")}
                        className="h-16 w-16 rounded-full"
                      >
                        <Speaker2Regular className="!h-7 !w-7" />
                      </Button>
                      <span className="text-xs font-medium text-muted">{t("语音")}</span>
                    </div>
                  ) : null}
                </div>

                <div className="flex items-center justify-center gap-8">
                  {activeCall.state === "ringing" ? (
                    <>
                      <Button
                        isIconOnly
                        variant="danger"
                        isDisabled={busy}
                        onPress={() => void handleHangup()}
                        aria-label={t("拒接")}
                        className="h-[68px] w-[68px] rounded-full bg-[#FF3B30] text-white shadow-[0_8px_24px_rgba(255,59,48,0.35)]"
                      >
                        <CallDismissRegular className="!h-8 !w-8" />
                      </Button>
                      <Button
                        isIconOnly
                        isDisabled={busy}
                        onPress={() => void handleAnswer()}
                        aria-label={t("接听")}
                        className="h-[68px] w-[68px] rounded-full bg-[#34C759] text-white shadow-[0_8px_24px_rgba(52,199,89,0.35)] hover:brightness-105"
                      >
                        <CallRegular className="!h-8 !w-8" />
                      </Button>
                    </>
                  ) : (
                    <Button
                      isIconOnly
                      variant="danger"
                      isDisabled={busy}
                      onPress={() => void handleHangup()}
                      aria-label={t("挂断")}
                      className="h-[68px] w-[68px] rounded-full bg-[#FF3B30] text-white shadow-[0_8px_24px_rgba(255,59,48,0.35)]"
                    >
                      <CallDismissRegular className="!h-8 !w-8" />
                    </Button>
                  )}
                </div>
              </div>
            )
          ) : (
            /* HeroUI 拨号键盘视图（手机端满屏布局） */
            <div className="flex min-h-0 flex-1 flex-col items-center justify-between pt-4 pb-5 lg:mt-5 lg:flex-none lg:justify-start lg:py-0">
              <div className="flex w-full flex-1 flex-col items-center justify-center gap-1.5 px-2 lg:mb-8 lg:flex-none">
                <input
                  type="tel"
                  value={dialNumber}
                  onChange={(e) => setDialNumber(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") void handleDial();
                  }}
                  placeholder={t("输入号码")}
                  className="w-full bg-transparent text-center text-[44px] font-medium leading-tight tracking-tight text-foreground tabular-nums outline-none placeholder:text-muted/45 sm:text-[42px]"
                />
              </div>

              <div className="flex shrink-0 flex-col items-center">
                <div className="grid grid-cols-3 gap-x-[clamp(16px,5.8vw,28px)] gap-y-[clamp(14px,2.2dvh,24px)] sm:gap-x-6 sm:gap-y-4">
                  {KEYPAD_ROWS.flat().map((k) => (
                    <Button
                      key={k.digit}
                      variant="tertiary"
                      onPress={() => pressDigit(k.digit)}
                      className={dialKeyClass}
                    >
                      <span
                        className={`text-[40px] font-normal leading-none tabular-nums sm:text-[38px] ${
                          k.digit === "*" ? "translate-y-[6px]" : ""
                        }`}
                      >
                        {k.digit}
                      </span>
                      {k.sub ? (
                        <span className="mt-1 text-[11px] font-semibold tracking-[0.16em] text-muted">
                          {k.sub}
                        </span>
                      ) : null}
                    </Button>
                  ))}
                </div>

                <div className="mt-[clamp(14px,2.2dvh,24px)] grid w-fit grid-cols-3 items-center justify-items-center gap-x-[clamp(16px,5.8vw,28px)] sm:mt-5 sm:gap-x-6">
                  <Button
                    isIconOnly
                    variant="ghost"
                    onPress={() => pressDigit("+")}
                    aria-label="+"
                    className={`${roundActionClass} text-[38px] font-light text-muted sm:text-[36px]`}
                  >
                    +
                  </Button>
                  <Button
                    isIconOnly
                    isDisabled={busy || !selectedLine?.ready}
                    onPress={() => void handleDial()}
                    aria-label={t("拨打")}
                    className={`${roundActionClass} bg-[#34C759] text-white shadow-[0_8px_22px_rgba(52,199,89,0.32)] hover:brightness-105 disabled:opacity-45`}
                  >
                    <CallRegular className="!h-10 !w-10" />
                  </Button>
                  {dialNumber ? (
                    <Button
                      isIconOnly
                      variant="ghost"
                      onPress={() => setDialNumber((prev) => prev.slice(0, -1))}
                      aria-label={t("退格")}
                      className={`${roundActionClass} text-muted`}
                    >
                      <BackspaceRegular className="!h-9 !w-9" />
                    </Button>
                  ) : (
                    <div className="h-[min(24.5vw,11.8dvh,108px)] w-[min(24.5vw,11.8dvh,108px)] sm:h-[90px] sm:w-[90px]" />
                  )}
                </div>
              </div>
            </div>
          )}
        </Card>

        {/* 右侧：手机端无边框通透列表，桌面端 HeroUI Card */}
        <div className={`relative min-h-0 flex-col ${mobileTab === "dialer" ? "hidden lg:block" : "flex flex-1"}`}>
          <Card className="flex min-h-0 w-full flex-1 flex-col overflow-hidden rounded-none border-0 bg-transparent p-0 shadow-none backdrop-blur-none lg:absolute lg:inset-0 lg:rounded-3xl lg:border lg:border-default/40 lg:bg-surface/90 lg:p-5 lg:shadow-sm lg:backdrop-blur-xl">
            <div className="mb-2 flex shrink-0 items-center justify-between gap-2 pt-0.5 lg:mb-3 lg:pt-0">
              <div className="no-scrollbar min-w-0 flex-1 overflow-x-auto">
                <Tabs
                  selectedKey={filter}
                  onSelectionChange={(k) => setFilter(String(k) as typeof filter)}
                  variant="primary"
                  className="w-fit"
                >
                  <Tabs.ListContainer>
                    <Tabs.List aria-label={t("通话筛选")} className="p-0.5">
                      {(
                        [
                          { id: "all", label: t("全部") },
                          { id: "assistant", label: t("AI 接听") },
                          { id: "outbound", label: t("呼出") },
                          { id: "inbound", label: t("呼入") },
                          { id: "recording", label: t("录音") },
                        ] as const
                      ).map((tab) => (
                        <Tabs.Tab
                          key={tab.id}
                          id={tab.id}
                          className="whitespace-nowrap px-3 py-1 text-xs font-medium"
                        >
                          {tab.label}
                          <Tabs.Indicator />
                        </Tabs.Tab>
                      ))}
                    </Tabs.List>
                  </Tabs.ListContainer>
                </Tabs>
              </div>
              <Button
                isIconOnly
                size="sm"
                variant="ghost"
                isDisabled={recordsLoading}
                onPress={() => void loadRecords()}
                aria-label={t("刷新")}
                className="shrink-0 rounded-full text-muted"
              >
                <ArrowSyncRegular className={recordsLoading ? "animate-spin" : ""} />
              </Button>
            </div>

            <div className="min-h-0 flex-1 overflow-y-auto pr-0.5">
              {filteredRecords.length === 0 ? (
                <div className="flex h-64 flex-col items-center justify-center text-sm text-muted">
                  <CallRegular className="mb-2 text-3xl opacity-40" />
                  <span>{t("暂无通话记录")}</span>
                </div>
              ) : (
                filteredRecords.map((rec, idx) => {
                  const isOutbound = rec.direction === "outbound";
                  const isMissed = !isOutbound && rec.status === "missed";
                  const sum = parseSummaryJson(rec.summaryJson);
                  const hasNotablePeer = isNotablePeer(rec.peerInfo);
                  const isAudioOpen = rec.hasRecording && expandedAudioId === rec.id;
                  const deviceLabel = rec.deviceName || rec.deviceId;
                  const lineHint = [
                    deviceLabel,
                    rec.localNumber,
                    rec.transport === "vowifi" ? "VoWiFi" : "VoLTE",
                  ]
                    .filter(Boolean)
                    .join(" · ");
                  const geoText = peerLocationText(rec.peerInfo);

                  return (
                    <div key={rec.id}>
                      {idx > 0 ? <Separator className="opacity-50" /> : null}
                      <div className="group rounded-xl px-1.5 py-2.5 transition-colors hover:bg-default/25 sm:px-2 sm:py-3">
                        <div className="flex items-center justify-between gap-2.5">
                          <button
                            type="button"
                            onClick={() => setDetailRecord(rec)}
                            className="flex min-w-0 flex-1 cursor-pointer items-center gap-3 text-left"
                          >
                            <div className="relative flex w-10 shrink-0 flex-col items-center">
                              <div className="relative">
                                <Avatar
                                  size="sm"
                                  color={isMissed ? "danger" : "default"}
                                  variant="soft"
                                  className="h-9 w-9"
                                >
                                  {rec.peerInfo?.avatarUrl ? (
                                    <Avatar.Image
                                      src={rec.peerInfo.avatarUrl}
                                      alt={rec.peerInfo.name || rec.peerNumber}
                                    />
                                  ) : null}
                                  <Avatar.Fallback>
                                    {isOutbound ? (
                                      <ArrowUpRightRegular className="text-base" />
                                    ) : (
                                      <ArrowDownLeftRegular className="text-base" />
                                    )}
                                  </Avatar.Fallback>
                                </Avatar>
                              </div>
                              {deviceLabel ? (
                                <span
                                  title={lineHint}
                                  className="relative z-10 -mt-1.5 max-w-[48px] truncate rounded-full bg-surface-secondary px-1.5 text-[9px] leading-[13px] font-medium text-muted ring-2 ring-surface"
                                >
                                  {deviceLabel}
                                </span>
                              ) : null}
                            </div>

                            <div className="min-w-0 flex-1">
                              <div className="flex flex-wrap items-center gap-1.5">
                                <span
                                  className={`truncate text-sm font-semibold tabular-nums ${
                                    isMissed ? "text-danger" : "text-foreground"
                                  }`}
                                >
                                  {rec.peerNumber || t("未知号码")}
                                </span>
                                {hasNotablePeer && rec.peerInfo?.tag ? (
                                  <Chip
                                    size="sm"
                                    variant="soft"
                                    color={riskToChipColor(rec.peerInfo.risk)}
                                    className="h-5 px-1.5"
                                  >
                                    <Chip.Label className="max-w-[120px] truncate text-[10px]">
                                      {rec.peerInfo.name || rec.peerInfo.tag}
                                    </Chip.Label>
                                  </Chip>
                                ) : null}
                                {rec.handledBy === "assistant" ? (
                                  <Chip size="sm" variant="soft" color="accent" className="h-5 px-1.5">
                                    <Chip.Label className="text-[10px]">AI</Chip.Label>
                                  </Chip>
                                ) : null}
                              </div>

                              {(geoText || rec.durationSeconds > 0 || isMissed) ? (
                                <div
                                  className="mt-0.5 flex min-w-0 items-center gap-1.5 text-[11px] text-muted tabular-nums"
                                  title={lineHint}
                                >
                                  {geoText ? <span className="truncate">{geoText}</span> : null}
                                  {geoText && (rec.durationSeconds > 0 || isMissed) ? (
                                    <span className="shrink-0 opacity-60">·</span>
                                  ) : null}
                                  {rec.durationSeconds > 0 ? (
                                    <span className="shrink-0">
                                      {t("时长")} {formatRecordDuration(rec.durationSeconds, lang)}
                                    </span>
                                  ) : isMissed ? (
                                    <span className="shrink-0 text-danger">{t("未接")}</span>
                                  ) : null}
                                </div>
                              ) : null}
                            </div>
                          </button>

                          <div className="flex shrink-0 items-center gap-1.5">
                            <span className="whitespace-nowrap text-[11px] font-medium text-muted tabular-nums sm:text-xs">
                              {formatRecordTime(rec.startedAt)}
                            </span>
                            <Dropdown>
                              <Button
                                isIconOnly
                                size="sm"
                                variant="ghost"
                                aria-label={t("更多操作")}
                                className="h-7 w-7 min-w-7 rounded-full text-muted"
                              >
                                <MoreHorizontalRegular className="h-4 w-4" />
                              </Button>
                              <Dropdown.Popover placement="bottom end" className="z-[3100] min-w-[144px]">
                                <Dropdown.Menu
                                  onAction={(key) => {
                                    if (key === "dial" && rec.peerNumber) {
                                      setDialNumber(rec.peerNumber);
                                      if (devices.some((d) => d.id === rec.deviceId)) {
                                        setSelectedDeviceId(rec.deviceId);
                                      }
                                      setMobileTab("dialer");
                                      void handleDial(rec.peerNumber);
                                    } else if (key === "audio" && rec.hasRecording) {
                                      setExpandedAudioId((cur) => (cur === rec.id ? null : rec.id));
                                    } else if (key === "delete") {
                                      void handleDeleteRecord(rec.id);
                                    }
                                  }}
                                >
                                  {rec.peerNumber ? (
                                    <Dropdown.Item id="dial" textValue={t("回拨")}>
                                      <CallRegular className="size-4 shrink-0 text-[#34C759]" />
                                      <Label>{t("回拨")}</Label>
                                    </Dropdown.Item>
                                  ) : null}
                                  {rec.hasRecording ? (
                                    <Dropdown.Item id="audio" textValue={isAudioOpen ? t("收起录音") : t("播放录音")}>
                                      {isAudioOpen ? (
                                        <PauseRegular className="size-4 shrink-0 text-accent" />
                                      ) : (
                                        <PlayRegular className="size-4 shrink-0 text-accent" />
                                      )}
                                      <Label>{isAudioOpen ? t("收起录音") : t("播放录音")}</Label>
                                    </Dropdown.Item>
                                  ) : null}
                                  <Dropdown.Item id="delete" textValue={t("删除")} variant="danger" className="text-danger">
                                    <DeleteRegular className="size-4 shrink-0 text-danger" />
                                    <Label className="text-danger">{t("删除")}</Label>
                                  </Dropdown.Item>
                                </Dropdown.Menu>
                              </Dropdown.Popover>
                            </Dropdown>
                          </div>
                        </div>

                        {sum ? (
                          <div className="mt-2 ml-[52px]">
                            <button
                              type="button"
                              onClick={() => setDetailRecord(rec)}
                              className="group/sum flex w-full cursor-pointer flex-col gap-1.5 rounded-2xl border border-accent/15 bg-accent/[0.045] px-3 py-2 text-left transition hover:border-accent/30 hover:bg-accent/[0.08] active:scale-[0.99] dark:border-accent/20 dark:bg-accent/[0.08]"
                            >
                              <div className="flex items-center justify-between gap-2">
                                <div className="flex min-w-0 items-center gap-1.5">
                                  <span className="flex h-4 w-4 shrink-0 items-center justify-center rounded-full bg-accent/15 text-accent">
                                    <BotRegular className="h-3 w-3" />
                                  </span>
                                  <span className="text-[11px] font-semibold text-accent">
                                    {t("AI 解析")}
                                  </span>
                                  {sum.category && sum.category !== "其他" ? (
                                    <Chip size="sm" variant="soft" color="accent" className="h-4 px-1.5">
                                      <Chip.Label className="text-[10px]">{sum.category}</Chip.Label>
                                    </Chip>
                                  ) : null}
                                </div>
                                <div className="flex shrink-0 items-center gap-1">
                                  {sum.urgency === "高" ? (
                                    <Chip size="sm" variant="soft" color="danger" className="h-4 px-1.5">
                                      <Chip.Label className="text-[10px]">{t("紧急")}</Chip.Label>
                                    </Chip>
                                  ) : null}
                                  {sum.callback && sum.callback !== "不需要" ? (
                                    <Chip size="sm" variant="soft" color="warning" className="h-4 px-1.5">
                                      <Chip.Label className="text-[10px]">{t("需回电")}</Chip.Label>
                                    </Chip>
                                  ) : null}
                                </div>
                              </div>
                              <div className="line-clamp-2 text-xs leading-relaxed text-foreground/85">
                                {sum.brief || sum.purpose || t("已由 AI 代接")}
                              </div>
                            </button>
                          </div>
                        ) : null}

                        {isAudioOpen ? (
                          <div className="mt-2 ml-[52px]">
                            <CompactAudioPlayer
                              src={`/api/call-records/${rec.id}/recording`}
                              downloadUrl={`/api/call-records/${rec.id}/recording?download=1`}
                              fallbackDuration={rec.durationSeconds}
                              autoPlay
                            />
                          </div>
                        ) : null}
                      </div>
                    </div>
                  );
                })
              )}
            </div>
          </Card>
        </div>
      </div>

      {/* 通话详情弹窗（简约苹果风） */}
      {detailRecord ? (
        <Modal>
          <Modal.Backdrop
            isOpen
            isDismissable
            onOpenChange={(open) => {
              if (!open) setDetailRecord(null);
            }}
            className="z-[3000] bg-black/35 backdrop-blur-md"
          >
            <Modal.Container placement="center" size="md" className="p-3 sm:p-4">
              <Modal.Dialog className="max-h-[calc(100dvh-1.5rem-env(safe-area-inset-top)-env(safe-area-inset-bottom))] w-full max-w-[min(460px,95vw)] overflow-hidden rounded-[28px] bg-surface/95 p-0 shadow-[0_24px_60px_rgba(0,0,0,0.2)] backdrop-blur-2xl">
                <Modal.CloseTrigger className="top-3.5 right-3.5" />
                {(() => {
                  const sum = parseSummaryJson(detailRecord.summaryJson);
                  const lines = parseTranscriptJson(detailRecord.transcriptJson);
                  const isMissed = detailRecord.direction !== "outbound" && detailRecord.status === "missed";
                  const geoText = peerLocationText(detailRecord.peerInfo);
                  const subParts = [
                    detailRecord.peerInfo?.name,
                    detailRecord.peerInfo?.tag && detailRecord.peerInfo.tag !== detailRecord.peerInfo.name
                      ? detailRecord.peerInfo.tag
                      : "",
                    geoText,
                  ].filter(Boolean);
                  const callMeta = [
                    detailRecord.direction === "outbound"
                      ? t("呼出")
                      : isMissed
                        ? t("未接")
                        : t("呼入"),
                    detailRecord.durationSeconds > 0
                      ? formatRecordDuration(detailRecord.durationSeconds, lang)
                      : "",
                    new Date(detailRecord.startedAt * 1000).toLocaleString(undefined, {
                      month: "numeric",
                      day: "numeric",
                      hour: "2-digit",
                      minute: "2-digit",
                    }),
                  ]
                    .filter(Boolean)
                    .join(" · ");
                  const lineMeta = [
                    detailRecord.deviceName || detailRecord.deviceId,
                    detailRecord.transport === "vowifi" ? "VoWiFi" : "VoLTE",
                  ]
                    .filter(Boolean)
                    .join(" · ");

                  return (
                    <>
                      {/* 顶部联系人信息（紧凑单行） */}
                      <Modal.Header className="shrink-0 flex-row items-center gap-3 px-5 pt-4 pb-3 pr-12 text-left">
                        <Avatar
                          size="md"
                          color={isMissed ? "danger" : "default"}
                          variant="soft"
                          className="h-10 w-10 shrink-0"
                        >
                          {detailRecord.peerInfo?.avatarUrl ? (
                            <Avatar.Image
                              src={detailRecord.peerInfo.avatarUrl}
                              alt={detailRecord.peerInfo.name || detailRecord.peerNumber}
                            />
                          ) : null}
                          <Avatar.Fallback>
                            {detailRecord.direction === "outbound" ? (
                              <ArrowUpRightRegular className="h-5 w-5" />
                            ) : (
                              <ArrowDownLeftRegular className="h-5 w-5" />
                            )}
                          </Avatar.Fallback>
                        </Avatar>
                        <div className="min-w-0 flex-1">
                          <div className="flex items-center gap-2">
                            <Modal.Heading className="truncate text-lg font-semibold leading-tight tracking-tight tabular-nums">
                              {detailRecord.peerNumber || t("未知号码")}
                            </Modal.Heading>
                            {detailRecord.peerInfo?.verdict &&
                            detailRecord.peerInfo.risk &&
                            detailRecord.peerInfo.risk !== "service" &&
                            detailRecord.peerInfo.risk !== "courier" ? (
                              <Chip size="sm" variant="soft" color={riskToChipColor(detailRecord.peerInfo.risk)} className="h-4 shrink-0 px-1.5">
                                <Chip.Label className="text-[10px]">{detailRecord.peerInfo.verdict}</Chip.Label>
                              </Chip>
                            ) : null}
                          </div>
                          <div className="mt-0.5 flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-xs text-muted">
                            {subParts.length > 0 ? <span className="truncate">{subParts.join(" · ")}</span> : null}
                            {detailRecord.peerNumber ? (
                              <button
                                type="button"
                                disabled={recheckingPeer}
                                onClick={async () => {
                                  setRecheckingPeer(true);
                                  try {
                                    const params = new URLSearchParams({
                                      number: detailRecord.peerNumber,
                                      online: "1",
                                      refresh: "1",
                                    });
                                    const res = await api<{ info: PhoneLookupInfo | null }>(
                                      `/phonebook/lookup?${params.toString()}`,
                                    );
                                    if (res.info) {
                                      setDetailRecord((prev) =>
                                        prev ? { ...prev, peerInfo: res.info ?? undefined } : prev,
                                      );
                                      setRecords((prev) =>
                                        prev.map((r) =>
                                          r.peerNumber === detailRecord.peerNumber
                                            ? { ...r, peerInfo: res.info ?? undefined }
                                            : r,
                                        ),
                                      );
                                    }
                                  } catch (e) {
                                    message.error(apiMessage(e));
                                  } finally {
                                    setRecheckingPeer(false);
                                  }
                                }}
                                className="inline-flex shrink-0 cursor-pointer items-center gap-0.5 text-[11px] font-medium text-accent transition hover:opacity-75 disabled:opacity-50"
                              >
                                <ArrowSyncRegular className={`h-3 w-3 ${recheckingPeer ? "animate-spin" : ""}`} />
                                <span>{recheckingPeer ? t("查询中") : t("复查")}</span>
                              </button>
                            ) : null}
                          </div>
                        </div>
                      </Modal.Header>
                      {detailRecord.peerInfo?.reasons?.length ? (
                        <div className="px-5 pb-2 text-[11px] text-muted">
                          {detailRecord.peerInfo.reasons.join("；")}
                        </div>
                      ) : null}

                      <Modal.Body className="min-h-0 flex-1 space-y-3 overflow-y-auto px-5 pb-4">
                        {/* iOS 分组式通话信息（替代堆叠的 Chips） */}
                        <div className="divide-y divide-default/40 rounded-2xl bg-surface-secondary/65 px-3.5 text-[13px]">
                          <div className="flex items-center justify-between gap-3 py-2.5">
                            <span className="text-muted">{t("通话")}</span>
                            <span className={`font-medium tabular-nums ${isMissed ? "text-danger" : "text-foreground"}`}>
                              {callMeta}
                            </span>
                          </div>
                          <div className="flex items-center justify-between gap-3 py-2.5">
                            <span className="text-muted">{t("线路")}</span>
                            <span className="truncate font-medium text-foreground tabular-nums">
                              {lineMeta}
                              {detailRecord.localNumber ? ` · ${detailRecord.localNumber}` : ""}
                            </span>
                          </div>
                        </div>

                        {/* Apple Intelligence 风格极简摘要卡 */}
                        {sum ? (
                          <div className="rounded-2xl bg-accent/[0.06] px-3.5 py-3 dark:bg-accent/[0.1]">
                            <div className="flex items-center justify-between gap-2">
                              <div className="flex items-center gap-1.5 text-xs font-semibold text-accent">
                                <BotRegular className="h-3.5 w-3.5" />
                                <span>{t("AI 摘要")}</span>
                              </div>
                              <div className="flex items-center gap-1">
                                {sum.urgency === "高" ? (
                                  <Chip size="sm" variant="soft" color="danger" className="h-4 px-1.5">
                                    <Chip.Label className="text-[10px]">{t("紧急")}</Chip.Label>
                                  </Chip>
                                ) : null}
                                {sum.callback && sum.callback !== "不需要" ? (
                                  <Chip size="sm" variant="soft" color="warning" className="h-4 px-1.5">
                                    <Chip.Label className="text-[10px]">{t("建议回电")}</Chip.Label>
                                  </Chip>
                                ) : null}
                              </div>
                            </div>
                            {sum.brief ? (
                              <p className="mt-1.5 text-[13px] leading-relaxed text-foreground">
                                {sum.brief}
                              </p>
                            ) : null}
                            {(sum.caller || sum.purpose) ? (
                              <div className="mt-2.5 space-y-1 border-t border-accent/10 pt-2 text-xs">
                                {sum.caller ? (
                                  <div className="flex justify-between gap-3">
                                    <span className="shrink-0 text-muted">{t("身份")}</span>
                                    <span className="text-right text-foreground/85">{sum.caller}</span>
                                  </div>
                                ) : null}
                                {sum.purpose ? (
                                  <div className="flex justify-between gap-3">
                                    <span className="shrink-0 text-muted">{t("目的")}</span>
                                    <span className="text-right text-foreground/85">{sum.purpose}</span>
                                  </div>
                                ) : null}
                              </div>
                            ) : null}
                            {sum.error ? (
                              <div className="mt-2 text-xs text-danger">异常：{sum.error}</div>
                            ) : null}
                          </div>
                        ) : null}

                        {/* 录音（置于对话记录上方） */}
                        {detailRecord.hasRecording ? (
                          <div className="rounded-2xl bg-surface-secondary/70 px-3 py-2">
                            <CompactAudioPlayer
                              src={`/api/call-records/${detailRecord.id}/recording`}
                              downloadUrl={`/api/call-records/${detailRecord.id}/recording?download=1`}
                              fallbackDuration={detailRecord.durationSeconds}
                            />
                          </div>
                        ) : null}

                        {/* iMessage 风格对话记录（无外框） */}
                        {lines.length > 0 ? (
                          <div className="space-y-2 pt-1">
                            <div className="px-1 text-[11px] font-medium text-muted">{t("对话记录")}</div>
                            <div className="max-h-56 space-y-1.5 overflow-y-auto px-0.5">
                              {lines.map((l, idx) => {
                                const isAI = l.role === "assistant";
                                return (
                                  <div key={idx} className={`flex ${isAI ? "justify-end" : "justify-start"}`}>
                                    <div
                                      className={`max-w-[82%] rounded-[18px] px-3.5 py-2 text-[13px] leading-snug ${
                                        isAI
                                          ? "rounded-br-[6px] bg-accent text-accent-foreground"
                                          : "rounded-bl-[6px] bg-surface-secondary text-foreground"
                                      }`}
                                    >
                                      {l.text}
                                    </div>
                                  </div>
                                );
                              })}
                            </div>
                          </div>
                        ) : detailRecord.handledBy === "assistant" ? (
                          <div className="py-2 text-center text-xs text-muted">{t("暂无对话记录")}</div>
                        ) : null}
                      </Modal.Body>

                      <Modal.Footer className="flex shrink-0 items-center justify-between gap-3 px-5 pt-1 pb-5">
                        <Button
                          variant="ghost"
                          size="sm"
                          onPress={() => {
                            const id = detailRecord.id;
                            setDetailRecord(null);
                            void handleDeleteRecord(id);
                          }}
                          className="rounded-full px-3 text-danger hover:bg-danger/10"
                        >
                          <DeleteRegular className="h-4 w-4 text-danger" />
                          <span>{t("删除")}</span>
                        </Button>
                        {detailRecord.peerNumber ? (
                          <Button
                            size="sm"
                            className="rounded-full bg-[#34C759] px-6 font-medium text-white shadow-sm hover:brightness-105"
                            onPress={() => {
                              const target = detailRecord;
                              setDetailRecord(null);
                              setDialNumber(target.peerNumber);
                              if (devices.some((d) => d.id === target.deviceId)) {
                                setSelectedDeviceId(target.deviceId);
                              }
                              setMobileTab("dialer");
                              void handleDial(target.peerNumber);
                            }}
                          >
                            <CallRegular className="h-4 w-4" />
                            <span>{t("回拨")}</span>
                          </Button>
                        ) : null}
                      </Modal.Footer>
                    </>
                  );
                })()}
              </Modal.Dialog>
            </Modal.Container>
          </Modal.Backdrop>
        </Modal>
      ) : null}
    </div>
  );
}
