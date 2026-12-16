import { useCallback, useEffect, useMemo, useRef, useState } from "react";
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
  PauseRegular,
  PlayRegular,
  Speaker2Regular,
} from "@fluentui/react-icons";
import { api, apiMessage } from "../api";
import { useI18n } from "../lib/i18n";
import { PcmCallAudioBridge } from "../lib/pcmAudio";
import { phoneRiskBadgeClass } from "../lib/phonebook";
import { CompactAudioPlayer } from "../components/CompactAudioPlayer";
import { PeerAvatar } from "../components/PeerAvatar";
import { Modal, Select, message } from "../components/ui";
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
    if (typeof item.mode === "number" && item.mode !== 0) {
      continue;
    }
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

export default function PhonePage() {
  const { t, lang } = useI18n();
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
  const [mobileTab, setMobileTab] = useState<"dialer" | "history">("dialer");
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

  const lineOptions = useMemo(
    () =>
      devices.map((d) => {
        const info = deviceLineInfo(d);
        const statusText = info.offline
          ? t("离线")
          : info.flightBlocked
            ? t("飞行")
            : info.vowifiReady
              ? "VoWiFi"
              : "VoLTE";
        return {
          value: d.id,
          label: (
            <span className="flex w-full items-center justify-between gap-2">
              <span className="flex min-w-0 items-center gap-1.5">
                <span className={`h-1.5 w-1.5 flex-shrink-0 rounded-full ${info.ready ? "bg-[#34C759]" : "bg-gray-400"}`} />
                <span className="truncate font-medium">{info.label}</span>
                {info.localNumber ? (
                  <span className="truncate text-xs text-gray-500 tabular-nums dark:text-gray-400">
                    {info.localNumber}
                  </span>
                ) : null}
              </span>
              <span className="flex-shrink-0 text-[11px] font-medium text-gray-400">{statusText}</span>
            </span>
          ),
        };
      }),
    [devices, t],
  );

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
      const ws = new WebSocket(`${proto}//${window.location.host}/api/devices/${encodeURIComponent(deviceId)}/calls/assistant/listen`);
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

  const iosKey =
    "flex h-[clamp(72px,10.8dvh,92px)] w-[clamp(72px,10.8dvh,92px)] sm:h-[92px] sm:w-[92px] flex-col items-center justify-center rounded-full bg-gray-200/75 text-gray-900 transition-all duration-150 hover:bg-gray-300/80 active:scale-95 dark:bg-white/[0.11] dark:text-white dark:hover:bg-white/[0.18] select-none";

  return (
    <div className="mx-auto flex h-[calc(100dvh-112px-env(safe-area-inset-bottom))] min-h-0 max-w-[1160px] flex-col gap-3 overflow-hidden lg:block lg:h-auto lg:space-y-4 lg:overflow-visible">
      {/* Mobile Top Bar: Line Selector (left) + Segmented Switcher (right) */}
      <div className="flex shrink-0 items-center justify-between gap-3 pt-1 lg:hidden">
        <div className="min-w-0 max-w-[175px]">
          <Select
            value={selectedDevice?.id || ""}
            onChange={(val) => setSelectedDeviceId(val)}
            options={lineOptions}
            placeholder={t("选择线路")}
            disabled={devices.length === 0 || Boolean(activeCall)}
            className="!w-auto [&>button]:h-[34px] [&>button]:w-auto [&>button]:max-w-full [&>button]:rounded-full [&>button]:border-transparent [&>button]:bg-gray-200/75 [&>button]:px-3 [&>button]:text-xs dark:[&>button]:bg-white/10 dark:[&>button]:hover:bg-white/15"
          />
        </div>
        <div className="inline-flex shrink-0 rounded-full bg-gray-200/75 p-1 dark:bg-white/10">
          <button
            type="button"
            onClick={() => setMobileTab("dialer")}
            className={`rounded-full px-3.5 py-1.5 text-xs font-medium transition ${
              mobileTab === "dialer"
                ? "bg-white text-gray-900 shadow-sm dark:bg-white/20 dark:text-white"
                : "text-gray-600 dark:text-gray-300"
            }`}
          >
            {t("键盘")}
          </button>
          <button
            type="button"
            onClick={() => setMobileTab("history")}
            className={`rounded-full px-3.5 py-1.5 text-xs font-medium transition ${
              mobileTab === "history"
                ? "bg-white text-gray-900 shadow-sm dark:bg-white/20 dark:text-white"
                : "text-gray-600 dark:text-gray-300"
            }`}
          >
            {t("最近通话")}
          </button>
        </div>
      </div>

      {/* Main 2-Column iOS Phone Workspace */}
      <div className="grid min-h-0 flex-1 grid-cols-1 gap-5 lg:grid-cols-[400px_minmax(0,1fr)]">
        {/* Left: iOS Dialer / In-Call Card */}
        <div className={`ui-card flex min-h-0 flex-col justify-between overflow-hidden px-2.5 py-4 sm:p-6 ${mobileTab === "history" ? "hidden lg:flex" : "flex"}`}>
          {/* Unified Line Selector (hidden during active call and on mobile where top bar shows it) */}
          {!activeCall ? (
            <div className="mx-auto hidden w-full max-w-[300px] lg:block">
              <Select
                value={selectedDevice?.id || ""}
                onChange={(val) => setSelectedDeviceId(val)}
                options={lineOptions}
                placeholder={t("选择线路")}
                disabled={devices.length === 0}
              />
            </div>
          ) : null}

          {selectedAssistant?.active ? (
            <div className="flex h-full min-h-0 flex-col justify-between gap-4 py-2 lg:min-h-[470px]">
              <div className="space-y-2 text-center">
                <div className="inline-flex items-center gap-1.5 rounded-full bg-indigo-500/12 px-3 py-1 text-xs font-semibold text-indigo-600 dark:text-indigo-300">
                  <BotRegular className="text-sm" />
                  <span>
                    {selectedAssistant.phase === "ending"
                      ? t("AI 正在道别")
                      : selectedAssistant.phase === "talking"
                        ? t("AI 正在通话")
                        : t("AI 正在连接")}
                  </span>
                </div>
                {(selectedAssistant.peerInfo || activeCall?.peerInfo)?.avatarUrl ? (
                  <div className="flex justify-center pt-1">
                    <PeerAvatar
                      avatarUrl={(selectedAssistant.peerInfo || activeCall?.peerInfo)?.avatarUrl}
                      alt={(selectedAssistant.peerInfo || activeCall?.peerInfo)?.name || selectedAssistant.number}
                      sizeClass="h-14 w-14"
                      fallback={null}
                    />
                  </div>
                ) : null}
                <div className="text-2xl font-medium tracking-tight text-gray-900 tabular-nums dark:text-white">
                  {selectedAssistant.number || activeCall?.number || t("未知号码")}
                </div>
                {(selectedAssistant.peerInfo || activeCall?.peerInfo)?.tag ? (
                  <div>
                    <span className="inline-flex items-center rounded-full bg-sky-500/12 px-2.5 py-0.5 text-xs font-medium text-sky-700 dark:text-sky-300">
                      {(selectedAssistant.peerInfo || activeCall?.peerInfo)?.tag}
                    </span>
                  </div>
                ) : null}
                {selectedAssistant.error ? (
                  <div className="rounded-lg bg-amber-500/10 px-3 py-1.5 text-xs text-amber-600 dark:text-amber-300">
                    {selectedAssistant.error}
                  </div>
                ) : null}
              </div>

              <div className="min-h-0 flex-1 space-y-2 overflow-y-auto rounded-2xl bg-gray-50/80 p-3 dark:bg-white/[0.04]">
                {(selectedAssistant.lines ?? []).length === 0 ? (
                  <div className="flex h-full items-center justify-center text-xs text-gray-400">
                    {t("等待对方或 AI 开口…")}
                  </div>
                ) : (
                  (selectedAssistant.lines ?? []).map((line, i) => (
                    <div key={i} className={`flex ${line.role === "assistant" ? "justify-end" : "justify-start"}`}>
                      <div
                        className={`max-w-[85%] rounded-2xl px-3 py-2 text-xs leading-relaxed ${
                          line.role === "assistant"
                            ? "bg-indigo-600 text-white"
                            : "bg-white text-gray-800 shadow-xs dark:bg-white/10 dark:text-gray-100"
                        }`}
                      >
                        {line.text}
                      </div>
                    </div>
                  ))
                )}
              </div>

              <div className="flex items-center justify-center gap-4">
                <button
                  type="button"
                  onClick={() => selectedDevice && void startListen(selectedDevice.id)}
                  className={`flex flex-col items-center gap-1 rounded-2xl px-4 py-2 text-xs font-medium transition ${
                    listening
                      ? "bg-indigo-600 text-white"
                      : "bg-gray-100 text-gray-700 hover:bg-gray-200 dark:bg-white/10 dark:text-gray-200"
                  }`}
                >
                  <HeadphonesRegular className="text-xl" />
                  <span>{listening ? t("停止旁听") : t("旁听")}</span>
                </button>
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => void handleAssistantAction("takeover")}
                  className="flex flex-col items-center gap-1 rounded-2xl bg-[#34C759] px-5 py-2 text-xs font-medium text-white shadow-sm transition hover:brightness-105 disabled:opacity-60"
                >
                  <CallRegular className="text-xl" />
                  <span>{t("我来接")}</span>
                </button>
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => void handleHangup()}
                  className="flex flex-col items-center gap-1 rounded-2xl bg-[#FF3B30] px-5 py-2 text-xs font-medium text-white shadow-sm transition hover:brightness-105 disabled:opacity-60"
                >
                  <CallDismissRegular className="text-xl" />
                  <span>{t("挂断")}</span>
                </button>
              </div>
            </div>
          ) : activeCall ? (
            /* iOS In-Call / Incoming View */
            inCallKeypadOpen ? (
              <div className="flex flex-col items-center lg:mt-4">
                <div className="mb-4 text-center sm:mb-7">
                  <div className="min-h-[32px] text-2xl font-normal tracking-tight text-gray-900 tabular-nums dark:text-white">
                    {dtmfHistory || activeCall.number}
                  </div>
                  <div className="mt-0.5 text-xs text-gray-500 tabular-nums dark:text-gray-400">
                    {activeCall.state === "active" ? formatDuration(elapsedSec) : t("通话中")}
                  </div>
                </div>

                <div className="grid grid-cols-3 gap-x-[clamp(16px,5.5vw,26px)] gap-y-[clamp(12px,2dvh,20px)] sm:gap-x-6 sm:gap-y-5">
                  {KEYPAD_ROWS.flat().map((k) => (
                    <button
                      key={k.digit}
                      type="button"
                      onClick={() => handleInCallDtmf(k.digit)}
                      className={iosKey}
                    >
                      <span
                        className={`text-[32px] font-light leading-none tabular-nums sm:text-[38px] ${
                          k.digit === "*" ? "translate-y-[5px]" : ""
                        }`}
                      >
                        {k.digit}
                      </span>
                      {k.sub ? (
                        <span className="mt-1 text-[10px] font-semibold tracking-[0.16em] text-gray-500 dark:text-gray-400">
                          {k.sub}
                        </span>
                      ) : null}
                    </button>
                  ))}
                </div>

                <div className="mt-[clamp(12px,2dvh,20px)] grid w-fit grid-cols-3 items-center justify-items-center gap-x-[clamp(16px,5.5vw,26px)] sm:mt-6 sm:gap-x-6">
                  <div className="h-[clamp(68px,10.2dvh,88px)] w-[clamp(68px,10.2dvh,88px)] sm:h-[92px] sm:w-[92px]" />
                  <button
                    type="button"
                    disabled={busy}
                    onClick={() => void handleHangup()}
                    className="flex h-[clamp(68px,10.2dvh,88px)] w-[clamp(68px,10.2dvh,88px)] items-center justify-center rounded-full bg-[#FF3B30] text-white shadow-[0_8px_24px_rgba(255,59,48,0.35)] transition hover:brightness-110 active:scale-95 disabled:opacity-60 sm:h-[92px] sm:w-[92px]"
                    title={t("挂断")}
                  >
                    <CallDismissRegular className="text-[32px] sm:text-[36px]" />
                  </button>
                  <button
                    type="button"
                    onClick={() => setInCallKeypadOpen(false)}
                    className="flex h-[clamp(68px,10.2dvh,88px)] w-[clamp(68px,10.2dvh,88px)] items-center justify-center rounded-full text-sm font-medium text-gray-600 transition hover:bg-gray-200/60 active:scale-95 dark:text-gray-300 dark:hover:bg-white/10 sm:h-[92px] sm:w-[92px]"
                  >
                    {t("隐藏")}
                  </button>
                </div>
              </div>
            ) : (
              <div className="flex h-full min-h-0 flex-col items-center justify-between py-4 text-center lg:min-h-[470px] lg:py-6">
                <div className="space-y-2">
                  {selectedLine ? (
                    <div className="inline-flex items-center gap-1.5 text-xs font-medium text-gray-500 dark:text-gray-400">
                      <span className="h-1.5 w-1.5 rounded-full bg-emerald-500" />
                      <span>
                        {selectedLine.label} · {selectedLine.vowifiReady ? "VoWiFi" : "VoLTE"}
                      </span>
                    </div>
                  ) : null}
                  {activeCall.peerInfo?.avatarUrl ? (
                    <div className="flex justify-center pt-1">
                      <PeerAvatar
                        avatarUrl={activeCall.peerInfo.avatarUrl}
                        alt={activeCall.peerInfo.name || activeCall.number}
                        sizeClass="h-16 w-16"
                        fallback={null}
                      />
                    </div>
                  ) : null}
                  <div className="text-4xl font-medium tracking-tight text-gray-900 tabular-nums dark:text-white">
                    {activeCall.number}
                  </div>
                  {activeCall.peerInfo?.tag ? (
                    <div>
                      <span
                        className={`inline-flex items-center rounded-full px-2.5 py-0.5 text-xs font-medium ${phoneRiskBadgeClass(activeCall.peerInfo.risk)}`}
                      >
                        {activeCall.peerInfo.tag}
                      </span>
                    </div>
                  ) : null}
                  <div className="text-base font-normal text-gray-500 tabular-nums dark:text-gray-400">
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
                        <div className="inline-flex items-center gap-2 rounded-full bg-indigo-500/12 px-3 py-1 text-xs font-medium text-indigo-600 dark:text-indigo-300">
                          <BotRegular />
                          <span>{countdownSec > 0 ? `AI 将在 ${countdownSec} 秒后接听` : "AI 正在准备接听…"}</span>
                        </div>
                      ) : null}
                      <div className="flex items-center gap-2">
                        <button
                          type="button"
                          disabled={busy}
                          onClick={() => void handleAssistantAction("answer")}
                          className="rounded-full bg-indigo-500/12 px-3 py-1 text-xs font-medium text-indigo-600 transition hover:bg-indigo-500/20 dark:text-indigo-300"
                        >
                          {countdownSec !== null ? t("现在交给 AI") : t("交给 AI")}
                        </button>
                        {countdownSec !== null ? (
                          <button
                            type="button"
                            onClick={() => void handleAssistantAction("skip")}
                            className="rounded-full bg-gray-200/70 px-3 py-1 text-xs font-medium text-gray-600 transition hover:bg-gray-300/70 dark:bg-white/10 dark:text-gray-300"
                          >
                            {t("不用 AI")}
                          </button>
                        ) : null}
                      </div>
                    </div>
                  ) : null}
                  {audioConnected ? (
                    <div className="pt-1">
                      <span className="inline-flex items-center gap-2 rounded-full bg-[#FF3B30]/12 px-3 py-1 text-xs font-medium text-[#FF3B30] dark:text-[#FF453A]">
                        <span className="h-2 w-2 animate-pulse rounded-full bg-[#FF3B30]" />
                        <span>{t("自动录音中")}</span>
                      </span>
                    </div>
                  ) : null}
                </div>

                <div className="flex items-center justify-center gap-10">
                  {activeCall.state === "active" || audioConnected ? (
                    <div className="flex flex-col items-center gap-2">
                      <button
                        type="button"
                        onClick={toggleMute}
                        className={`flex h-[66px] w-[66px] items-center justify-center rounded-full transition active:scale-95 ${
                          muted
                            ? "bg-gray-900 text-white dark:bg-white dark:text-gray-900"
                            : "bg-gray-100 text-gray-900 hover:bg-gray-200 dark:bg-white/[0.1] dark:text-white dark:hover:bg-white/[0.16]"
                        }`}
                        title={muted ? t("取消静音") : t("静音")}
                      >
                        {muted ? <MicOffRegular className="h-7 w-7" /> : <MicRegular className="h-7 w-7" />}
                      </button>
                      <span className="text-xs font-medium text-gray-600 dark:text-gray-300">
                        {muted ? t("已静音") : t("静音")}
                      </span>
                    </div>
                  ) : null}

                  {activeCall.state !== "ringing" ? (
                    <div className="flex flex-col items-center gap-2">
                      <button
                        type="button"
                        onClick={() => setInCallKeypadOpen(true)}
                        className="flex h-[66px] w-[66px] items-center justify-center rounded-full bg-gray-100 text-gray-900 transition hover:bg-gray-200 active:scale-95 dark:bg-white/[0.1] dark:text-white dark:hover:bg-white/[0.16]"
                        title={t("拨号键盘")}
                      >
                        <svg className="h-7 w-7 fill-current" viewBox="0 0 24 24" aria-hidden="true">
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
                      </button>
                      <span className="text-xs font-medium text-gray-600 dark:text-gray-300">{t("拨号键盘")}</span>
                    </div>
                  ) : null}

                  {activeCall.state === "active" && !audioConnected && selectedDevice ? (
                    <div className="flex flex-col items-center gap-2">
                      <button
                        type="button"
                        onClick={() => void startAudio(selectedDevice.id, activeCall.id, activeRecordIdRef.current)}
                        className="flex h-[66px] w-[66px] items-center justify-center rounded-full bg-gray-100 text-gray-900 transition hover:bg-gray-200 active:scale-95 dark:bg-white/[0.1] dark:text-white dark:hover:bg-white/[0.16]"
                        title={t("语音")}
                      >
                        <Speaker2Regular className="h-7 w-7" />
                      </button>
                      <span className="text-xs font-medium text-gray-600 dark:text-gray-300">{t("语音")}</span>
                    </div>
                  ) : null}
                </div>

                <div className="flex items-center justify-center gap-8">
                  {activeCall.state === "ringing" ? (
                    <>
                      <button
                        type="button"
                        disabled={busy}
                        onClick={() => void handleHangup()}
                        className="flex h-[68px] w-[68px] items-center justify-center rounded-full bg-[#FF3B30] text-white shadow-[0_8px_24px_rgba(255,59,48,0.35)] transition hover:brightness-110 active:scale-95 disabled:opacity-60"
                        title={t("拒接")}
                      >
                        <CallDismissRegular className="text-3xl" />
                      </button>
                      <button
                        type="button"
                        disabled={busy}
                        onClick={() => void handleAnswer()}
                        className="flex h-[68px] w-[68px] items-center justify-center rounded-full bg-[#34C759] text-white shadow-[0_8px_24px_rgba(52,199,89,0.35)] transition hover:brightness-110 active:scale-95 disabled:opacity-60"
                        title={t("接听")}
                      >
                        <CallRegular className="text-3xl" />
                      </button>
                    </>
                  ) : (
                    <button
                      type="button"
                      disabled={busy}
                      onClick={() => void handleHangup()}
                      className="flex h-[68px] w-[68px] items-center justify-center rounded-full bg-[#FF3B30] text-white shadow-[0_8px_24px_rgba(255,59,48,0.35)] transition hover:brightness-110 active:scale-95 disabled:opacity-60"
                      title={t("挂断")}
                    >
                      <CallDismissRegular className="text-3xl" />
                    </button>
                  )}
                </div>
              </div>
            )
          ) : (
            /* iOS Keypad View */
            <div className="flex min-h-0 flex-1 flex-col items-center justify-center lg:mt-6 lg:flex-none lg:justify-start">
              <input
                type="tel"
                value={dialNumber}
                onChange={(e) => setDialNumber(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter") void handleDial();
                }}
                placeholder={t("输入号码")}
                className="mb-8 w-full bg-transparent text-center text-3xl font-normal tracking-tight text-gray-900 tabular-nums outline-none placeholder:text-gray-300 dark:text-white dark:placeholder:text-gray-600 sm:mb-9 lg:mb-10"
              />

              <div className="flex flex-col items-center">
                <div className="grid grid-cols-3 gap-x-[clamp(16px,5.5vw,26px)] gap-y-[clamp(12px,2dvh,20px)] sm:gap-x-6 sm:gap-y-5">
                  {KEYPAD_ROWS.flat().map((k) => (
                    <button
                      key={k.digit}
                      type="button"
                      onClick={() => pressDigit(k.digit)}
                      onContextMenu={(e) => {
                        if (k.digit === "0") {
                          e.preventDefault();
                          pressDigit("+");
                        }
                      }}
                      className={iosKey}
                    >
                      <span
                        className={`text-[32px] font-light leading-none tabular-nums sm:text-[38px] ${
                          k.digit === "*" ? "translate-y-[5px]" : ""
                        }`}
                      >
                        {k.digit}
                      </span>
                      {k.sub ? (
                        <span className="mt-1 text-[10px] font-semibold tracking-[0.16em] text-gray-500 dark:text-gray-400">
                          {k.sub}
                        </span>
                      ) : null}
                    </button>
                  ))}
                </div>

                <div className="mt-[clamp(12px,2dvh,20px)] grid w-fit grid-cols-3 items-center justify-items-center gap-x-[clamp(16px,5.5vw,26px)] sm:mt-6 sm:gap-x-6">
                  <button
                    type="button"
                    onClick={() => pressDigit("+")}
                    className="flex h-[clamp(72px,10.8dvh,92px)] w-[clamp(72px,10.8dvh,92px)] items-center justify-center rounded-full text-[30px] font-light text-gray-500 transition hover:bg-gray-200/60 active:scale-95 dark:text-gray-400 dark:hover:bg-white/10 sm:h-[92px] sm:w-[92px] sm:text-[32px]"
                    title="+"
                  >
                    +
                  </button>
                  <button
                    type="button"
                    disabled={busy || !selectedLine?.ready}
                    onClick={() => void handleDial()}
                    className="flex h-[clamp(72px,10.8dvh,92px)] w-[clamp(72px,10.8dvh,92px)] items-center justify-center rounded-full bg-[#34C759] text-white shadow-[0_8px_24px_rgba(52,199,89,0.35)] transition hover:brightness-105 active:scale-95 disabled:opacity-45 sm:h-[92px] sm:w-[92px]"
                    title={t("拨打")}
                  >
                    <CallRegular className="text-[32px] sm:text-[36px]" />
                  </button>
                  {dialNumber ? (
                    <button
                      type="button"
                      onClick={() => setDialNumber((prev) => prev.slice(0, -1))}
                      onDoubleClick={() => setDialNumber("")}
                      className="flex h-[clamp(72px,10.8dvh,92px)] w-[clamp(72px,10.8dvh,92px)] items-center justify-center rounded-full text-gray-500 transition hover:bg-gray-200/60 active:scale-95 dark:text-gray-400 dark:hover:bg-white/10 sm:h-[92px] sm:w-[92px]"
                      title={t("退格")}
                    >
                      <BackspaceRegular className="text-[28px] sm:text-[30px]" />
                    </button>
                  ) : (
                    <div className="h-[clamp(72px,10.8dvh,92px)] w-[clamp(72px,10.8dvh,92px)] sm:h-[92px] sm:w-[92px]" />
                  )}
                </div>
              </div>
            </div>
          )}
        </div>

        {/* Right: iOS Recents / Call History & Recordings */}
        <div className={`relative min-h-0 flex-col ${mobileTab === "dialer" ? "hidden lg:block" : "flex flex-1"}`}>
          <div className="ui-card flex min-h-0 w-full flex-1 flex-col overflow-hidden p-5 lg:absolute lg:inset-0">
            <div className="mb-3 flex shrink-0 flex-wrap items-center justify-between gap-2">
            <div className="inline-flex rounded-full bg-gray-200/70 p-1 dark:bg-white/10">
              {(
                [
                  { id: "all", label: t("全部") },
                  { id: "assistant", label: t("AI 接听") },
                  { id: "outbound", label: t("呼出") },
                  { id: "inbound", label: t("呼入") },
                  { id: "recording", label: t("录音") },
                ] as const
              ).map((tab) => (
                <button
                  key={tab.id}
                  type="button"
                  onClick={() => setFilter(tab.id)}
                  className={`rounded-full px-3.5 py-1 text-xs font-medium transition ${
                    filter === tab.id
                      ? "bg-white text-gray-900 shadow-sm dark:bg-white/20 dark:text-white"
                      : "text-gray-600 hover:text-gray-900 dark:text-gray-300 dark:hover:text-white"
                  }`}
                >
                  {tab.label}
                </button>
              ))}
            </div>
            <button
              type="button"
              onClick={() => void loadRecords()}
              disabled={recordsLoading}
              className="inline-flex h-8 w-8 cursor-pointer items-center justify-center rounded-full text-gray-500 transition hover:bg-gray-200/60 active:scale-95 dark:text-gray-400 dark:hover:bg-white/10"
              title={t("刷新")}
            >
              <ArrowSyncRegular className={recordsLoading ? "animate-spin" : ""} />
            </button>
          </div>

          <div className="min-h-0 flex-1 divide-y divide-gray-200/60 overflow-y-auto pr-0.5 dark:divide-white/[0.06]">
            {filteredRecords.length === 0 ? (
              <div className="flex h-64 flex-col items-center justify-center text-sm text-gray-400">
                <CallRegular className="mb-2 text-3xl opacity-40" />
                <span>{t("暂无通话记录")}</span>
              </div>
            ) : (
              filteredRecords.map((rec) => {
                const isOutbound = rec.direction === "outbound";
                const isMissed = !isOutbound && rec.status === "missed";
                const sum = parseSummaryJson(rec.summaryJson);
                const hasNotablePeer = Boolean(
                  rec.peerInfo?.name || (rec.peerInfo?.risk && rec.peerInfo.risk !== "service"),
                );
                const isAudioOpen = rec.hasRecording && expandedAudioId === rec.id;
                const deviceLabel = rec.deviceName || rec.deviceId;
                const lineHint = [
                  deviceLabel,
                  rec.localNumber,
                  rec.transport === "vowifi" ? "VoWiFi" : "VoLTE",
                ]
                  .filter(Boolean)
                  .join(" · ");
                const geoParts = [rec.peerInfo?.region, rec.peerInfo?.carrier].filter(Boolean);
                const geoText =
                  geoParts.length > 0
                    ? Array.from(new Set(geoParts)).join(" · ")
                    : !hasNotablePeer
                      ? rec.peerInfo?.tag || ""
                      : "";

                return (
                  <div
                    key={rec.id}
                    className="group px-2 py-3 transition hover:bg-gray-100/40 dark:hover:bg-white/[0.02]"
                  >
                    <div className="flex items-center justify-between gap-3">
                      <div className="flex min-w-0 flex-1 items-center">
                        <button
                          type="button"
                          onClick={() => setDetailRecord(rec)}
                          className="group/peer flex min-w-0 max-w-full cursor-pointer items-center gap-3 text-left"
                        >
                          <div className="relative flex w-10 shrink-0 flex-col items-center">
                            <div className="relative">
                              <PeerAvatar
                                avatarUrl={rec.peerInfo?.avatarUrl}
                                alt={rec.peerInfo?.name || rec.peerNumber}
                                sizeClass="h-9 w-9"
                                fallbackClassName={`bg-gray-100 dark:bg-white/10 ${
                                  isMissed ? "text-[#FF3B30] dark:text-[#FF453A]" : "text-gray-500 dark:text-gray-400"
                                }`}
                                fallback={
                                  isOutbound ? (
                                    <ArrowUpRightRegular className="text-base" />
                                  ) : (
                                    <ArrowDownLeftRegular className="text-base" />
                                  )
                                }
                              />
                              {rec.peerInfo?.avatarUrl ? (
                                <span
                                  className={`absolute -top-0.5 -right-0.5 flex h-4 w-4 items-center justify-center rounded-full bg-white ring-1 ring-black/10 dark:bg-gray-900 dark:ring-white/20 ${
                                    isMissed ? "text-[#FF3B30] dark:text-[#FF453A]" : "text-gray-500 dark:text-gray-300"
                                  }`}
                                >
                                  {isOutbound ? (
                                    <ArrowUpRightRegular className="text-[10px]" />
                                  ) : (
                                    <ArrowDownLeftRegular className="text-[10px]" />
                                  )}
                                </span>
                              ) : null}
                            </div>
                            {deviceLabel ? (
                              <span
                                title={lineHint}
                                className="relative z-10 -mt-2 max-w-[44px] truncate rounded-full bg-gray-200 px-1.5 py-[1px] text-[9px] leading-[13px] font-medium text-gray-700 ring-2 ring-white dark:bg-[#2a2d35] dark:text-gray-200 dark:ring-[#18191d]"
                              >
                                {deviceLabel}
                              </span>
                            ) : null}
                          </div>

                          <div className="min-w-0 flex-1">
                            <div className="flex items-center gap-2">
                              <span
                                className={`truncate text-[14px] font-semibold tabular-nums transition-colors ${
                                  isMissed
                                    ? "text-[#FF3B30] group-hover/peer:text-[#FF3B30]/80 dark:text-[#FF453A]"
                                    : "text-gray-900 group-hover/peer:text-indigo-500 dark:text-white dark:group-hover/peer:text-indigo-400"
                                }`}
                              >
                                {rec.peerNumber || t("未知号码")}
                              </span>
                              {hasNotablePeer && rec.peerInfo?.tag ? (
                                <span
                                  className={`inline-flex max-w-[150px] shrink-0 truncate rounded-md px-1.5 py-0.5 text-[10px] font-medium ${phoneRiskBadgeClass(rec.peerInfo.risk)}`}
                                  title={rec.peerInfo.verdict || rec.peerInfo.tag}
                                >
                                  {rec.peerInfo.name || rec.peerInfo.tag}
                                </span>
                              ) : null}
                              {rec.handledBy === "assistant" ? (
                                <span className="inline-flex shrink-0 items-center rounded-md bg-indigo-500/12 px-1.5 py-0.5 text-[10px] font-medium text-indigo-500 dark:text-indigo-300">
                                  AI
                                </span>
                              ) : null}
                            </div>

                            {(geoText || rec.durationSeconds > 0 || isMissed) ? (
                              <div
                                className="mt-0.5 flex min-w-0 items-center gap-1.5 text-[11px] text-gray-500 tabular-nums dark:text-gray-400"
                                title={lineHint}
                              >
                                {geoText ? <span className="truncate">{geoText}</span> : null}
                                {geoText && (rec.durationSeconds > 0 || isMissed) ? (
                                  <span className="shrink-0 opacity-60">·</span>
                                ) : null}
                                {rec.durationSeconds > 0 ? (
                                  <span className="shrink-0 text-gray-400 dark:text-gray-500">
                                    {t("时长")} {formatRecordDuration(rec.durationSeconds, lang)}
                                  </span>
                                ) : isMissed ? (
                                  <span className="shrink-0 text-[#FF3B30]/90 dark:text-[#FF453A]/90">{t("未接")}</span>
                                ) : null}
                              </div>
                            ) : null}
                          </div>
                        </button>
                      </div>

                      <div className="flex shrink-0 items-center gap-2.5">
                        <div className="whitespace-nowrap text-right text-xs font-medium text-gray-500 tabular-nums dark:text-gray-400">
                          {formatRecordTime(rec.startedAt)}
                        </div>

                        <div className="flex items-center gap-1">
                          {rec.hasRecording ? (
                            <button
                              type="button"
                              onClick={() => setExpandedAudioId((cur) => (cur === rec.id ? null : rec.id))}
                              className={`flex h-7 w-7 cursor-pointer items-center justify-center rounded-full transition-all duration-150 active:scale-90 ${
                                isAudioOpen
                                  ? "bg-indigo-500 text-white shadow-sm hover:bg-indigo-600"
                                  : "text-gray-400 hover:scale-105 hover:bg-indigo-500/12 hover:text-indigo-500 dark:text-gray-400 dark:hover:text-indigo-400"
                              }`}
                              title={isAudioOpen ? t("收起录音") : t("播放录音")}
                            >
                              {isAudioOpen ? <PauseRegular className="text-sm" /> : <PlayRegular className="text-sm" />}
                            </button>
                          ) : (
                            <span className="h-7 w-7" aria-hidden="true" />
                          )}
                          {rec.peerNumber ? (
                            <button
                              type="button"
                              onClick={() => {
                                setDialNumber(rec.peerNumber);
                                if (devices.some((d) => d.id === rec.deviceId)) {
                                  setSelectedDeviceId(rec.deviceId);
                                }
                                setMobileTab("dialer");
                                void handleDial(rec.peerNumber);
                              }}
                              className="flex h-7 w-7 cursor-pointer items-center justify-center rounded-full text-gray-400 transition-all duration-150 hover:scale-105 hover:bg-[#34C759]/12 hover:text-[#34C759] active:scale-90 dark:text-gray-500 dark:hover:text-[#34C759]"
                              title={t("回拨")}
                            >
                              <CallRegular className="text-sm" />
                            </button>
                          ) : (
                            <span className="h-7 w-7" aria-hidden="true" />
                          )}
                          <button
                            type="button"
                            onClick={() => void handleDeleteRecord(rec.id)}
                            className="flex h-7 w-7 cursor-pointer items-center justify-center rounded-full text-gray-400 transition-all duration-150 hover:scale-105 hover:bg-rose-500/12 hover:text-rose-500 active:scale-90 dark:text-gray-500 dark:hover:text-rose-400"
                            title={t("删除")}
                          >
                            <DeleteRegular className="text-sm" />
                          </button>
                        </div>
                      </div>
                    </div>

                    {sum ? (
                      <div className="mt-2 ml-[52px]">
                        <button
                          type="button"
                          onClick={() => setDetailRecord(rec)}
                          className="flex w-full cursor-pointer items-center gap-2 rounded-lg bg-gray-100/80 px-2.5 py-1.5 text-left text-[11px] text-gray-600 transition hover:bg-gray-200/75 dark:bg-white/[0.04] dark:text-gray-300 dark:hover:bg-white/[0.08]"
                        >
                          <BotRegular className="shrink-0 text-xs text-indigo-400" />
                          {sum.category && sum.category !== "其他" ? (
                            <span className="shrink-0 font-medium text-indigo-500 dark:text-indigo-300">
                              {sum.category}
                            </span>
                          ) : null}
                          <span className="min-w-0 flex-1 truncate">{sum.brief || sum.purpose || t("已由 AI 代接")}</span>
                          {sum.urgency === "高" ? (
                            <span className="shrink-0 rounded bg-rose-500/12 px-1.5 py-0.5 text-[10px] font-medium text-rose-600 dark:text-rose-300">
                              {t("紧急")}
                            </span>
                          ) : null}
                          {sum.callback && sum.callback !== "不需要" ? (
                            <span className="shrink-0 rounded bg-amber-500/12 px-1.5 py-0.5 text-[10px] font-medium text-amber-600 dark:text-amber-300">
                              {t("需回电")}
                            </span>
                          ) : null}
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
                );
              })
            )}
          </div>
          </div>
        </div>
      </div>
      {detailRecord ? (
        <Modal
          open
          title={`通话详情 · ${detailRecord.peerNumber || t("未知号码")}`}
          onClose={() => setDetailRecord(null)}
        >
          {(() => {
            const sum = parseSummaryJson(detailRecord.summaryJson);
            const lines = parseTranscriptJson(detailRecord.transcriptJson);
            return (
              <div className="space-y-4 text-xs">
                <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-gray-500 dark:text-gray-400">
                  <span>{detailRecord.deviceName || detailRecord.deviceId}</span>
                  {detailRecord.localNumber ? <span>· 本机 {detailRecord.localNumber}</span> : null}
                  <span>· {detailRecord.transport === "vowifi" ? "VoWiFi" : "VoLTE"}</span>
                  <span>· {new Date(detailRecord.startedAt * 1000).toLocaleString()}</span>
                  {detailRecord.durationSeconds > 0 ? <span>· 时长 {formatDuration(detailRecord.durationSeconds)}</span> : null}
                </div>
                {(detailRecord.peerInfo?.tag || detailRecord.peerNumber) ? (
                  <div className="flex items-start justify-between gap-3 rounded-xl bg-gray-50/80 p-3 dark:bg-white/[0.04]">
                    <div className="flex min-w-0 items-center gap-3">
                      {detailRecord.peerInfo?.avatarUrl ? (
                        <PeerAvatar
                          avatarUrl={detailRecord.peerInfo.avatarUrl}
                          alt={detailRecord.peerInfo.name || detailRecord.peerNumber}
                          sizeClass="h-10 w-10"
                          fallback={null}
                        />
                      ) : null}
                      <div className="min-w-0">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="font-semibold text-gray-900 dark:text-white">
                            {detailRecord.peerInfo?.name || detailRecord.peerNumber}
                          </span>
                          {detailRecord.peerInfo?.verdict ? (
                            <span
                              className={`rounded-full px-2 py-0.5 text-[10px] font-medium ${phoneRiskBadgeClass(detailRecord.peerInfo.risk)}`}
                            >
                              {detailRecord.peerInfo.verdict}
                            </span>
                          ) : null}
                        </div>
                        {detailRecord.peerInfo?.tag ? (
                          <div className="mt-0.5 text-gray-500 dark:text-gray-400">{detailRecord.peerInfo.tag}</div>
                        ) : null}
                        {detailRecord.peerInfo?.reasons?.length ? (
                          <div className="mt-0.5 text-[11px] text-gray-400">
                            {detailRecord.peerInfo.reasons.join("；")}
                          </div>
                        ) : null}
                      </div>
                    </div>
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
                              setDetailRecord((prev) => (prev ? { ...prev, peerInfo: res.info ?? undefined } : prev));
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
                        className="shrink-0 rounded-lg border border-gray-200 px-2.5 py-1 text-[11px] font-medium text-gray-600 transition hover:bg-gray-100 disabled:opacity-50 dark:border-white/15 dark:text-gray-300 dark:hover:bg-white/10"
                      >
                        {recheckingPeer ? t("查询中…") : t("在线复查")}
                      </button>
                    ) : null}
                  </div>
                ) : null}
                {detailRecord.hasRecording ? (
                  <CompactAudioPlayer
                    src={`/api/call-records/${detailRecord.id}/recording`}
                    downloadUrl={`/api/call-records/${detailRecord.id}/recording?download=1`}
                    fallbackDuration={detailRecord.durationSeconds}
                  />
                ) : null}
                {sum ? (
                  <div className="grid grid-cols-2 gap-x-4 gap-y-1.5 rounded-xl bg-indigo-50/70 p-3 dark:bg-indigo-500/10">
                    <div><span className="text-gray-500 dark:text-gray-400">来电身份：</span>{sum.caller}</div>
                    <div><span className="text-gray-500 dark:text-gray-400">紧急程度：</span>{sum.urgency}</div>
                    <div className="col-span-2"><span className="text-gray-500 dark:text-gray-400">来电目的：</span>{sum.purpose}</div>
                    <div className="col-span-2"><span className="text-gray-500 dark:text-gray-400">回电建议：</span>{sum.callback}</div>
                    {sum.error ? <div className="col-span-2 text-rose-500">异常：{sum.error}</div> : null}
                  </div>
                ) : null}
                {(lines.length > 0 || detailRecord.handledBy === "assistant") ? (
                  <div className="max-h-72 space-y-2 overflow-y-auto">
                    {lines.length === 0 ? (
                      <div className="py-4 text-center text-gray-400">{t("暂无对话记录")}</div>
                    ) : (
                      lines.map((l, idx) => (
                        <div key={idx} className={`flex ${l.role === "assistant" ? "justify-end" : "justify-start"}`}>
                          <div
                            className={`max-w-[85%] rounded-2xl px-3 py-2 ${
                              l.role === "assistant"
                                ? "bg-indigo-600 text-white"
                                : "bg-gray-100 text-gray-800 dark:bg-white/10 dark:text-gray-100"
                            }`}
                          >
                            {l.text}
                          </div>
                        </div>
                      ))
                    )}
                  </div>
                ) : null}
              </div>
            );
          })()}
        </Modal>
      ) : null}
    </div>
  );
}
