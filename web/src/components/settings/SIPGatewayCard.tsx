import { useCallback, useEffect, useState } from "react";
import {
  ArrowSyncRegular,
  CallRegular,
  CheckmarkRegular,
  ChevronDownRegular,
  ChevronUpRegular,
  DeleteRegular,
  InfoRegular,
  PhoneRegular,
} from "@fluentui/react-icons";
import { api, apiMessage } from "../../api";
import { useI18n } from "../../lib/i18n";
import type { DeviceListItem } from "../../types";
import { Button } from "../ui/Button";
import { Input } from "../ui/Input";
import { Select } from "../ui/Select";
import { Switch } from "../ui/Switch";
import { Tag } from "../ui/Tag";
import { message } from "../ui/message";
import { CardDecor, CardIcon, CardTitle } from "./Cards";
import { NotificationDeviceScope, PasswordInput, SegmentedTabs } from "./controls";

interface SIPGatewayConfigDTO {
  enabled: boolean;
  mode?: "client" | "server";
  listenAddress?: string;
  server: string;
  port: number;
  transport: "tls" | "tcp" | "udp";
  network: "ipv6" | "auto" | "ipv4";
  domain: string;
  username: string;
  authUsername: string;
  hasPassword: boolean;
  targetUri: string;
  allowedCallers: string[];
  defaultDeviceId: string;
  deviceIds: string[];
  autoBridgeOutbound: boolean;
  rtpIp: string;
  rtpPortMin: number;
  rtpPortMax: number;
  registerExpires: number;
  yakPushToken?: string;
  yakAlertToken?: string;
  yakPushEnv?: "production" | "development";
  yakPushEncrypt?: boolean;
  hasYakPushSecret?: boolean;
}

interface SIPGatewayActiveCall {
  deviceId: string;
  deviceLabel: string;
  peerNumber: string;
  direction: string;
  transport: string;
  state: string;
  startedAt: string;
}

interface SIPGatewayStatusDTO {
  enabled: boolean;
  state: "disabled" | "connecting" | "registered" | "error";
  lastError?: string;
  registeredAt?: string;
  localAddress?: string;
  remoteAddress?: string;
  lastRemoteAddress?: string;
  lastSeenAt?: string;
  activeCall?: SIPGatewayActiveCall;
}

interface SIPGatewayResponse {
  config: SIPGatewayConfigDTO;
  status: SIPGatewayStatusDTO;
}

interface SIPGatewayForm {
  enabled: boolean;
  mode: "client" | "server";
  listenAddress: string;
  server: string;
  port: string;
  transport: "tls" | "tcp" | "udp";
  network: "ipv6" | "auto" | "ipv4";
  domain: string;
  username: string;
  authUsername: string;
  password: string;
  hasPassword: boolean;
  clearPassword: boolean;
  targetUri: string;
  allowedCallersText: string;
  defaultDeviceId: string;
  deviceIds: string[] | null;
  autoBridgeOutbound: boolean;
  rtpIp: string;
  rtpPortMin: string;
  rtpPortMax: string;
  registerExpires: string;
  yakPushToken: string;
  yakAlertToken: string;
  yakPushSecret: string;
  hasYakPushSecret: boolean;
  clearYakPushSecret: boolean;
  yakPushEnv: "production" | "development";
  yakPushEncrypt: boolean;
}

const DEFAULT_FORM: SIPGatewayForm = {
  enabled: false,
  mode: "client",
  listenAddress: "",
  server: "sip.linphone.org",
  port: "5061",
  transport: "tls",
  network: "ipv6",
  domain: "",
  username: "",
  authUsername: "",
  password: "",
  hasPassword: false,
  clearPassword: false,
  targetUri: "",
  allowedCallersText: "",
  defaultDeviceId: "",
  deviceIds: null,
  autoBridgeOutbound: false,
  rtpIp: "",
  rtpPortMin: "",
  rtpPortMax: "",
  registerExpires: "300",
  yakPushToken: "",
  yakAlertToken: "",
  yakPushSecret: "",
  hasYakPushSecret: false,
  clearYakPushSecret: false,
  yakPushEnv: "production",
  yakPushEncrypt: false,
};

const LABEL_CLASS = "text-xs font-bold uppercase tracking-wider text-gray-500";
const LABEL_ROW_CLASS = "flex h-5 items-center justify-between gap-2";
const SECTION_CARD_CLASS = "space-y-4 rounded-xl border border-gray-200/80 bg-gray-50/60 p-4 dark:border-white/10 dark:bg-white/[0.03]";

function formFromDTO(cfg: SIPGatewayConfigDTO): SIPGatewayForm {
  const mode = cfg.mode === "server" ? "server" : "client";
  return {
    enabled: cfg.enabled === true,
    mode,
    listenAddress: cfg.listenAddress || "",
    server: cfg.server || "sip.linphone.org",
    port: String(cfg.port || (mode === "server" ? 5060 : 5061)),
    transport: cfg.transport || (mode === "server" ? "udp" : "tls"),
    network: cfg.network || (mode === "server" ? "auto" : "ipv6"),
    domain: cfg.domain && cfg.domain !== cfg.server ? cfg.domain : "",
    username: cfg.username || "",
    authUsername: cfg.authUsername || "",
    password: "",
    hasPassword: cfg.hasPassword === true,
    clearPassword: false,
    targetUri: cfg.targetUri || "",
    allowedCallersText: (cfg.allowedCallers || []).join(", "),
    defaultDeviceId: cfg.defaultDeviceId || "",
    deviceIds: cfg.deviceIds && cfg.deviceIds.length > 0 ? cfg.deviceIds : null,
    autoBridgeOutbound: cfg.autoBridgeOutbound === true,
    rtpIp: cfg.rtpIp || "",
    rtpPortMin: cfg.rtpPortMin > 0 ? String(cfg.rtpPortMin) : "",
    rtpPortMax: cfg.rtpPortMax > 0 ? String(cfg.rtpPortMax) : "",
    registerExpires: String(cfg.registerExpires || 300),
    yakPushToken: cfg.yakPushToken || "",
    yakAlertToken: cfg.yakAlertToken || "",
    yakPushSecret: "",
    hasYakPushSecret: cfg.hasYakPushSecret === true,
    clearYakPushSecret: false,
    yakPushEnv: cfg.yakPushEnv === "development" ? "development" : "production",
    yakPushEncrypt: cfg.yakPushEncrypt === true,
  };
}

function statusMeta(
  state: SIPGatewayStatusDTO["state"],
  mode: SIPGatewayForm["mode"],
  hasYakPush: boolean,
  t: (s: string) => string,
) {
  switch (state) {
    case "registered":
      return { type: "success" as const, label: mode === "server" ? t("手机已在线") : t("已注册") };
    case "connecting":
      if (mode === "server" && hasYakPush) {
        return { type: "info" as const, label: t("推送待机") };
      }
      return { type: "warning" as const, label: mode === "server" ? t("等待手机注册") : t("连接中") };
    case "error":
      return { type: "danger" as const, label: t("连接异常") };
    default:
      return { type: "info" as const, label: t("未启用") };
  }
}

export function SIPGatewayCard({
  devices,
  devicesFailed,
}: {
  devices: DeviceListItem[] | null;
  devicesFailed: boolean;
}) {
  const { t } = useI18n();
  const [form, setForm] = useState<SIPGatewayForm>(DEFAULT_FORM);
  const [status, setStatus] = useState<SIPGatewayStatusDTO>({ enabled: false, state: "disabled" });
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [reconnecting, setReconnecting] = useState(false);
  const [testingCall, setTestingCall] = useState(false);
  const [showAdvanced, setShowAdvanced] = useState(false);
  const [showYakImport, setShowYakImport] = useState(false);
  const [yakJsonText, setYakJsonText] = useState("");

  const patch = (next: Partial<SIPGatewayForm>) => setForm((prev) => ({ ...prev, ...next }));

  const fetchSettings = useCallback(async (onlyStatus: boolean) => {
    try {
      const data = await api<SIPGatewayResponse>("/settings/sip-gateway");
      setStatus(data.status || { enabled: false, state: "disabled" });
      if (!onlyStatus && data.config) {
        setForm(formFromDTO(data.config));
      }
      setLoading(false);
    } catch {
      if (!onlyStatus) {
        setLoading(false);
        message.error(t("SIP 语音网关配置加载失败"));
      }
    }
  }, [t]);

  useEffect(() => {
    void fetchSettings(false);
  }, [fetchSettings]);

  useEffect(() => {
    if (!status.enabled && status.state === "disabled") return;
    const timer = window.setInterval(() => {
      void fetchSettings(true);
    }, 5000);
    return () => window.clearInterval(timer);
  }, [status.enabled, status.state, fetchSettings]);

  const onSave = async () => {
    const port = Number.parseInt(form.port.trim() || "5061", 10);
    if (!Number.isFinite(port) || port < 1 || port > 65535) {
      message.error(t("SIP 端口必须在 1 到 65535 之间"));
      return;
    }
    const rtpPortMin = form.rtpPortMin.trim() ? Number.parseInt(form.rtpPortMin.trim(), 10) : 0;
    const rtpPortMax = form.rtpPortMax.trim() ? Number.parseInt(form.rtpPortMax.trim(), 10) : 0;
    const registerExpires = form.registerExpires.trim() ? Number.parseInt(form.registerExpires.trim(), 10) : 300;
    const allowedCallers = form.allowedCallersText
      .split(/[\n,;]+/)
      .map((item) => item.trim())
      .filter(Boolean);

    setSaving(true);
    try {
      const body: Record<string, unknown> = {
        enabled: form.enabled,
        mode: form.mode,
        listenAddress: form.listenAddress.trim(),
        server: form.server.trim(),
        port,
        transport: form.transport,
        network: form.network,
        domain: form.domain.trim(),
        username: form.username.trim(),
        authUsername: form.authUsername.trim(),
        clearPassword: form.clearPassword,
        targetUri: form.targetUri.trim(),
        allowedCallers,
        defaultDeviceId: form.defaultDeviceId,
        deviceIds: form.deviceIds ?? [],
        autoBridgeOutbound: form.autoBridgeOutbound,
        rtpIp: form.rtpIp.trim(),
        rtpPortMin: Number.isFinite(rtpPortMin) ? rtpPortMin : 0,
        rtpPortMax: Number.isFinite(rtpPortMax) ? rtpPortMax : 0,
        registerExpires: Number.isFinite(registerExpires) ? registerExpires : 300,
        yakPushToken: form.yakPushToken.trim(),
        yakAlertToken: form.yakAlertToken.trim(),
        clearYakPushSecret: form.clearYakPushSecret,
        yakPushEnv: form.yakPushEnv,
        yakPushEncrypt: form.yakPushEncrypt,
      };
      if (form.password.trim() !== "") {
        body.password = form.password;
      }
      if (form.yakPushSecret.trim() !== "") {
        body.yakPushSecret = form.yakPushSecret.trim();
      }
      const data = await api<SIPGatewayResponse>("/settings/sip-gateway", {
        method: "PUT",
        body,
      });
      setStatus(data.status || { enabled: false, state: "disabled" });
      if (data.config) {
        setForm(formFromDTO(data.config));
      }
      message.success(t("SIP 语音网关配置已保存"));
    } catch (error) {
      message.error(apiMessage(error) || t("SIP 语音网关配置保存失败"));
    } finally {
      setSaving(false);
    }
  };

  const onReconnect = async () => {
    setReconnecting(true);
    try {
      await api("/settings/sip-gateway/reconnect", { method: "POST", body: {} });
      message.success(t("已触发重新连接"));
      window.setTimeout(() => void fetchSettings(true), 1000);
    } catch (error) {
      message.error(apiMessage(error) || t("重新连接失败"));
    } finally {
      setReconnecting(false);
    }
  };

  const onTestCall = async () => {
    setTestingCall(true);
    try {
      await api("/settings/sip-gateway/test-call", { method: "POST", body: {} });
      message.success(t("已发起测试来电，请留意手机 Linphone 来电提醒"));
      window.setTimeout(() => void fetchSettings(true), 1000);
    } catch (error) {
      message.error(apiMessage(error) || t("测试来电发起失败"));
    } finally {
      setTestingCall(false);
    }
  };

  const isServer = form.mode === "server";
  const hasYakPushConfigured =
    isServer &&
    ((form.yakPushToken.trim() !== "" && (form.hasYakPushSecret || form.yakPushSecret.trim() !== "")) ||
      form.yakAlertToken.trim() !== "");
  const badge = statusMeta(status.state, form.mode, hasYakPushConfigured, t);

  const remoteDisplay = (() => {
    if (status.remoteAddress) return status.remoteAddress;
    if (isServer && status.lastRemoteAddress) {
      return `${status.lastRemoteAddress}（${hasYakPushConfigured ? t("推送待机") : t("已离线")}）`;
    }
    if (isServer && hasYakPushConfigured) {
      return t("待机中（来电/短信将通过 APNs 唤醒）");
    }
    return "--";
  })();

  const onApplyYakJson = (raw: string) => {
    setYakJsonText(raw);
    const firstBrace = raw.indexOf("{");
    const lastBrace = raw.lastIndexOf("}");
    if (firstBrace < 0 || lastBrace <= firstBrace) return;
    try {
      const parsed = JSON.parse(raw.slice(firstBrace, lastBrace + 1)) as Record<string, unknown>;
      const next: Partial<SIPGatewayForm> = {};
      const filled: string[] = [];
      if (typeof parsed.token === "string" && parsed.token.trim()) {
        next.yakPushToken = parsed.token.trim();
        filled.push("VoIP Token");
      }
      const alertTok =
        typeof parsed.alert_token === "string"
          ? parsed.alert_token
          : typeof parsed.alertToken === "string"
            ? parsed.alertToken
            : "";
      if (alertTok.trim()) {
        next.yakAlertToken = alertTok.trim();
        filled.push("Alert Token");
      }
      if (typeof parsed.push_secret === "string" && parsed.push_secret.trim()) {
        next.yakPushSecret = parsed.push_secret.trim();
        next.clearYakPushSecret = false;
        filled.push("Push Secret");
      }
      if (parsed.environment === "development" || parsed.environment === "production") {
        next.yakPushEnv = parsed.environment;
      }
      if (Object.keys(next).length > 0) {
        patch(next);
        setYakJsonText("");
        setShowYakImport(false);
        const suffix = filled.length > 0 ? ` (${filled.join(" / ")})` : "";
        message.success(`${t("已解析 YakPhone 推送凭据")}${suffix}，${t("请点击“保存网关配置”生效")}`);
      }
    } catch {
      // Wait for complete JSON paste.
    }
  };
  const deviceExtensions = (devices ?? []).filter((d) => (d.sipExtension || "").trim() !== "");
  const deviceOptions = [
    { value: "", label: t("自动选择首个在线设备") },
    ...(devices ?? []).map((d) => ({
      value: d.id,
      label: d.name ? `${d.name} (${d.id})` : d.id,
    })),
  ];

  return (
    <div className="ui-card group relative overflow-hidden p-8 lg:col-span-2">
      <CardDecor />
      <div className="relative z-10 mb-6 flex flex-col gap-4 sm:flex-row sm:items-center sm:justify-between">
        <div className="flex items-center gap-3">
          <CardIcon>
            <CallRegular className="text-[24px]" />
          </CardIcon>
          <div>
            <div className="flex flex-wrap items-center gap-2.5">
              <CardTitle
                title={t("SIP 语音网关")}
                subtitle={
                  isServer
                    ? t("手机 SIP 客户端直连本机，单账号直接拨号并接收 VoWiFi / 蜂窝来电")
                    : t("通过外部 SIP 服务器转发 VoWiFi 与蜂窝来电到手机端")
                }
              />
              <Tag type={badge.type}>{badge.label}</Tag>
            </div>
          </div>
        </div>
        <div className="flex items-center gap-3">
          <div className="flex items-center gap-2">
            <span className="text-xs font-medium text-gray-600 dark:text-gray-300">{t("启用")}</span>
            <Switch
              checked={form.enabled}
              disabled={loading || saving}
              onChange={(enabled) => patch({ enabled })}
              ariaLabel={t("启用 SIP 语音网关")}
            />
          </div>
          <Button
            variant="primary"
            loading={saving}
            disabled={loading}
            onClick={() => void onSave()}
            className="!border-0"
            icon={<CheckmarkRegular />}
          >
            {t("保存网关配置")}
          </Button>
        </div>
      </div>

      {loading ? (
        <div className="p-6 text-sm text-gray-500 dark:text-gray-400">{t("正在加载 SIP 语音网关配置…")}</div>
      ) : (
        <div className="relative z-10 space-y-6">
          {(status.enabled || status.state !== "disabled") && (
            <div className="rounded-xl border border-gray-200/80 bg-gray-50/70 p-4 dark:border-white/10 dark:bg-white/5">
              <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
                <div className="space-y-1 text-xs text-gray-600 dark:text-gray-300">
                  <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
                    <span>
                      {isServer ? t("监听地址") : t("本机出口")}：<span className="font-mono">{status.localAddress || "--"}</span>
                    </span>
                    <span>
                      {isServer ? t("已注册手机") : t("远端节点")}：<span className="font-mono">{remoteDisplay}</span>
                    </span>
                  </div>
                  {status.activeCall ? (
                    <div className="font-medium text-indigo-600 dark:text-indigo-400">
                      {t("当前通话")}：{status.activeCall.deviceLabel} · {status.activeCall.peerNumber} ({status.activeCall.state})
                    </div>
                  ) : null}
                  {status.lastError ? (
                    <div className="text-red-600 dark:text-red-400">
                      {t("最近错误")}：{status.lastError}
                    </div>
                  ) : null}
                </div>
                <div className="flex shrink-0 items-center gap-2">
                  <Button
                    size="small"
                    plain
                    loading={reconnecting}
                    onClick={() => void onReconnect()}
                    icon={<ArrowSyncRegular />}
                  >
                    {isServer ? t("重启服务") : t("重新连接")}
                  </Button>
                  <Button
                    size="small"
                    variant="primary"
                    plain
                    loading={testingCall}
                    disabled={status.state !== "registered" && !hasYakPushConfigured}
                    onClick={() => void onTestCall()}
                    icon={<PhoneRegular />}
                  >
                    {t("测试来电")}
                  </Button>
                </div>
              </div>
            </div>
          )}

          {/* 运行模式分段切换 */}
          <div className="[&>div]:mb-0">
            <SegmentedTabs
              value={form.mode}
              onChange={(val) => {
                const nextMode = val as SIPGatewayForm["mode"];
                const nextPort = nextMode === "server" && form.port === "5061"
                  ? "5060"
                  : nextMode === "client" && form.transport === "tls" && form.port === "5060"
                    ? "5061"
                    : form.port;
                const nextNetwork = nextMode === "server" && form.network === "ipv6"
                  ? "auto"
                  : form.network;
                patch({ mode: nextMode, port: nextPort, network: nextNetwork });
              }}
              tabs={[
                { key: "server", label: t("内置 SIP 服务器（单账号直连）") },
                { key: "client", label: t("外连 SIP 服务器（如 Linphone）") },
              ]}
            />
          </div>

          {/* 分区 1：连接与账号配置 */}
          <div className={SECTION_CARD_CLASS}>
            <div className="text-sm font-semibold text-gray-800 dark:text-gray-100">
              {isServer ? t("服务与登录凭据") : t("外部 SIP 服务器与账号")}
            </div>

            {isServer ? (
              <>
                <div className="grid grid-cols-1 gap-4 md:grid-cols-3">
                  <div className="space-y-1">
                    <div className={LABEL_ROW_CLASS}>
                      <label className={LABEL_CLASS}>{t("监听端口（UDP+TCP）")}</label>
                    </div>
                    <Input
                      value={form.port}
                      onChange={(e) => patch({ port: e.target.value })}
                      placeholder="5060"
                      className="font-mono"
                    />
                  </div>
                  <div className="space-y-1">
                    <div className={LABEL_ROW_CLASS}>
                      <label className={LABEL_CLASS}>{t("IP 网络栈")}</label>
                    </div>
                    <Select
                      value={form.network}
                      onChange={(val) => patch({ network: val as SIPGatewayForm["network"] })}
                      options={[
                        { value: "auto", label: t("自动双栈（IPv4 + IPv6）") },
                        { value: "ipv6", label: t("仅 IPv6（推荐纯 IPv6 环境）") },
                        { value: "ipv4", label: t("仅 IPv4") },
                      ]}
                    />
                  </div>
                  <div className="space-y-1">
                    <div className={LABEL_ROW_CLASS}>
                      <label className={LABEL_CLASS}>{t("默认拨出设备")}</label>
                    </div>
                    <Select
                      value={form.defaultDeviceId}
                      onChange={(defaultDeviceId) => patch({ defaultDeviceId })}
                      options={deviceOptions}
                    />
                  </div>
                </div>

                <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
                  <div className="space-y-1">
                    <div className={LABEL_ROW_CLASS}>
                      <label className={LABEL_CLASS}>{t("全局登录账号（选填）")}</label>
                    </div>
                    <Input
                      value={form.username}
                      onChange={(e) => patch({ username: e.target.value })}
                      placeholder={t("留空则仅使用各设备独立分机号")}
                      className="font-mono"
                    />
                  </div>
                  <div className="space-y-1">
                    <div className={LABEL_ROW_CLASS}>
                      <label className={LABEL_CLASS}>{t("SIP 统一登录密码")}</label>
                      {form.hasPassword && !form.clearPassword ? (
                        <button
                          type="button"
                          onClick={() => patch({ clearPassword: true, password: "" })}
                          className="inline-flex items-center gap-1 text-[11px] text-red-500 hover:underline"
                        >
                          <DeleteRegular className="h-3 w-3" />
                          {t("清除密码")}
                        </button>
                      ) : null}
                    </div>
                    <PasswordInput
                      value={form.password}
                      onChange={(password) => patch({ password, clearPassword: false })}
                      placeholder={
                        form.clearPassword
                          ? t("保存后将清除已存密码")
                          : form.hasPassword
                            ? t("已保存密码，留空保持不变")
                            : t("输入 SIP 账号密码")
                      }
                      autoComplete="new-password"
                    />
                    <p className="text-[11px] text-gray-500 dark:text-gray-400">
                      {t("所有设备独立分机与全局账号共用此登录密码（用于公网鉴权防盗打）。")}
                    </p>
                  </div>
                </div>
                {deviceExtensions.length > 0 ? (
                  <div className="flex flex-wrap items-center gap-2 rounded-lg border border-gray-200/70 bg-white/70 px-3 py-2 text-xs dark:border-white/10 dark:bg-black/20">
                    <span className="font-medium text-gray-600 dark:text-gray-300">{t("已配置设备分机")}：</span>
                    {deviceExtensions.map((d) => (
                      <Tag key={d.id} type="info">
                        {d.name ? `${d.name}: ${d.sipExtension}` : `${d.id}: ${d.sipExtension}`}
                      </Tag>
                    ))}
                  </div>
                ) : null}
              </>
            ) : (
              <>
                <div className="grid grid-cols-1 gap-4 md:grid-cols-4">
                  <div className="space-y-1 md:col-span-2">
                    <div className={LABEL_ROW_CLASS}>
                      <label className={LABEL_CLASS}>{t("SIP 服务器")}</label>
                    </div>
                    <Input
                      value={form.server}
                      onChange={(e) => patch({ server: e.target.value })}
                      placeholder="sip.linphone.org"
                      className="font-mono"
                    />
                  </div>
                  <div className="space-y-1">
                    <div className={LABEL_ROW_CLASS}>
                      <label className={LABEL_CLASS}>{t("端口")}</label>
                    </div>
                    <Input
                      value={form.port}
                      onChange={(e) => patch({ port: e.target.value })}
                      placeholder="5061"
                      className="font-mono"
                    />
                  </div>
                  <div className="space-y-1">
                    <div className={LABEL_ROW_CLASS}>
                      <label className={LABEL_CLASS}>{t("传输协议")}</label>
                    </div>
                    <Select
                      value={form.transport}
                      onChange={(val) => {
                        const nextTransport = val as SIPGatewayForm["transport"];
                        const nextPort = nextTransport === "tls" && form.port === "5060"
                          ? "5061"
                          : nextTransport !== "tls" && form.port === "5061"
                            ? "5060"
                            : form.port;
                        patch({ transport: nextTransport, port: nextPort });
                      }}
                      options={[
                        { value: "tls", label: "TLS (5061)" },
                        { value: "tcp", label: "TCP (5060)" },
                        { value: "udp", label: "UDP (5060)" },
                      ]}
                    />
                  </div>
                </div>

                <div className="grid grid-cols-1 gap-4 md:grid-cols-3">
                  <div className="space-y-1">
                    <div className={LABEL_ROW_CLASS}>
                      <label className={LABEL_CLASS}>{t("IP 网络栈")}</label>
                    </div>
                    <Select
                      value={form.network}
                      onChange={(val) => patch({ network: val as SIPGatewayForm["network"] })}
                      options={[
                        { value: "ipv6", label: t("仅 IPv6（推荐纯 IPv6 环境）") },
                        { value: "auto", label: t("自动（IPv6 优先）") },
                        { value: "ipv4", label: t("仅 IPv4") },
                      ]}
                    />
                  </div>
                  <div className="space-y-1">
                    <div className={LABEL_ROW_CLASS}>
                      <label className={LABEL_CLASS}>{t("网关账号用户名（账号 B）")}</label>
                    </div>
                    <Input
                      value={form.username}
                      onChange={(e) => patch({ username: e.target.value })}
                      placeholder="vocat_gw"
                      className="font-mono"
                    />
                  </div>
                  <div className="space-y-1">
                    <div className={LABEL_ROW_CLASS}>
                      <label className={LABEL_CLASS}>{t("网关账号密码")}</label>
                      {form.hasPassword && !form.clearPassword ? (
                        <button
                          type="button"
                          onClick={() => patch({ clearPassword: true, password: "" })}
                          className="inline-flex items-center gap-1 text-[11px] text-red-500 hover:underline"
                        >
                          <DeleteRegular className="h-3 w-3" />
                          {t("清除密码")}
                        </button>
                      ) : null}
                    </div>
                    <PasswordInput
                      value={form.password}
                      onChange={(password) => patch({ password, clearPassword: false })}
                      placeholder={
                        form.clearPassword
                          ? t("保存后将清除已存密码")
                          : form.hasPassword
                            ? t("已保存密码，留空保持不变")
                            : t("输入 SIP 账号密码")
                      }
                      autoComplete="new-password"
                    />
                  </div>
                </div>

                <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
                  <div className="space-y-1">
                    <div className={LABEL_ROW_CLASS}>
                      <label className={LABEL_CLASS}>{t("接收端手机账号 / SIP URI（账号 A）")}</label>
                    </div>
                    <Input
                      value={form.targetUri}
                      onChange={(e) => patch({ targetUri: e.target.value })}
                      placeholder="me 或 sip:me@sip.linphone.org"
                      className="font-mono"
                    />
                    <p className="text-[11px] text-gray-500 dark:text-gray-400">
                      {t("手机端 Linphone 登录此账号后，VoCat 来电会自动呼叫该账号并触发 iOS 锁屏提醒。")}
                    </p>
                  </div>
                  <div className="space-y-1">
                    <div className={LABEL_ROW_CLASS}>
                      <label className={LABEL_CLASS}>{t("默认拨出设备")}</label>
                    </div>
                    <Select
                      value={form.defaultDeviceId}
                      onChange={(defaultDeviceId) => patch({ defaultDeviceId })}
                      options={deviceOptions}
                    />
                    <p className="text-[11px] text-gray-500 dark:text-gray-400">
                      {t("通过 SIP 消息或二次拨号发起去电时默认使用的模组或 VoWiFi 线路。")}
                    </p>
                  </div>
                </div>

                <div className="space-y-1">
                  <div className={LABEL_ROW_CLASS}>
                    <label className={LABEL_CLASS}>{t("允许触发去电的白名单账号（选填）")}</label>
                  </div>
                  <Input
                    value={form.allowedCallersText}
                    onChange={(e) => patch({ allowedCallersText: e.target.value })}
                    placeholder={t("留空则仅允许上方“接收端手机账号”")}
                    className="font-mono"
                  />
                </div>
              </>
            )}
          </div>

          {/* 分区 2（仅内置服务器模式）：YakPhone 自建来电推送 */}
          {isServer ? (
            <div className={SECTION_CARD_CLASS}>
              <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
                <div>
                  <div className="text-sm font-semibold text-gray-800 dark:text-gray-100">
                    {t("YakPhone 自建推送（APNs 来电与短信，选填）")}
                  </div>
                  <p className="text-[11px] text-gray-500 dark:text-gray-400">
                    {t("直连 Apple APNs 唤醒后台/锁屏中的 YakPhone 并推送短信，无需中继服务器或 Pro 订阅。")}
                  </p>
                </div>
                <div className="flex shrink-0 items-center gap-2">
                  {hasYakPushConfigured ? (
                    <Tag type="success">{t("已配置推送")}</Tag>
                  ) : null}
                  <Button
                    size="small"
                    plain
                    onClick={() => setShowYakImport((v) => !v)}
                  >
                    {t("粘贴 JSON 导入")}
                  </Button>
                </div>
              </div>

              {showYakImport ? (
                <div className="space-y-1">
                  <div className={LABEL_ROW_CLASS}>
                    <label className={LABEL_CLASS}>{t("快捷导入：粘贴 YakPhone 导出的推送 JSON")}</label>
                  </div>
                  <textarea
                    rows={4}
                    value={yakJsonText}
                    onChange={(e) => onApplyYakJson(e.target.value)}
                    placeholder='{"token":"...","alert_token":"...","push_secret":"...","environment":"production"}'
                    className="w-full rounded-lg border border-[#dcdfe6] bg-white px-3 py-2 font-mono text-xs text-gray-800 outline-none transition focus:border-[#0064FF] dark:border-white/15 dark:bg-black/20 dark:text-gray-100"
                  />
                </div>
              ) : null}

              <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
                <div className="space-y-1">
                  <div className={LABEL_ROW_CLASS}>
                    <label className={LABEL_CLASS}>{t("Yak VoIP Token")}</label>
                  </div>
                  <Input
                    value={form.yakPushToken}
                    onChange={(e) => patch({ yakPushToken: e.target.value })}
                    placeholder={t("64 位十六进制 VoIP token")}
                    className="font-mono"
                  />
                </div>
                <div className="space-y-1">
                  <div className={LABEL_ROW_CLASS}>
                    <label className={LABEL_CLASS}>{t("Yak Alert Token")}</label>
                  </div>
                  <Input
                    value={form.yakAlertToken}
                    onChange={(e) => patch({ yakAlertToken: e.target.value })}
                    placeholder={t("64 位十六进制普通 APNs token")}
                    className="font-mono"
                  />
                </div>
                <div className="space-y-1">
                  <div className={LABEL_ROW_CLASS}>
                    <label className={LABEL_CLASS}>{t("Yak Push Secret")}</label>
                    {form.hasYakPushSecret && !form.clearYakPushSecret ? (
                      <button
                        type="button"
                        onClick={() => patch({ clearYakPushSecret: true, yakPushSecret: "" })}
                        className="inline-flex items-center gap-1 text-[11px] text-red-500 hover:underline"
                      >
                        <DeleteRegular className="h-3 w-3" />
                        {t("清除密钥")}
                      </button>
                    ) : null}
                  </div>
                  <PasswordInput
                    value={form.yakPushSecret}
                    onChange={(yakPushSecret) => patch({ yakPushSecret, clearYakPushSecret: false })}
                    placeholder={
                      form.clearYakPushSecret
                        ? t("保存后将清除已存密钥")
                        : form.hasYakPushSecret
                          ? t("已保存密钥，留空保持不变")
                          : t("粘贴 32 字节 Base64 push_secret")
                    }
                    autoComplete="new-password"
                  />
                </div>

                <div className="space-y-1">
                  <div className={LABEL_ROW_CLASS}>
                    <label className={LABEL_CLASS}>{t("APNs 推送环境")}</label>
                  </div>
                  <Select
                    value={form.yakPushEnv}
                    onChange={(val) => patch({ yakPushEnv: val as SIPGatewayForm["yakPushEnv"] })}
                    options={[
                      { value: "production", label: "production (App Store)" },
                      { value: "development", label: "development (Sandbox)" },
                    ]}
                  />
                </div>
                <div className="space-y-1 md:col-span-2">
                  <div className={LABEL_ROW_CLASS}>
                    <label className={LABEL_CLASS}>{t("载荷加密（AES-256-GCM）")}</label>
                  </div>
                  <div className="flex h-8 items-center justify-between gap-3 rounded-lg border border-[#dcdfe6] bg-white px-3 dark:border-white/15 dark:bg-black/20">
                    <span className="truncate text-xs text-gray-600 dark:text-gray-300">
                      {t("端到端加密推送来电号码与短信内容")}
                    </span>
                    <Switch
                      checked={form.yakPushEncrypt}
                      onChange={(yakPushEncrypt) => patch({ yakPushEncrypt })}
                      ariaLabel={t("启用 AES-256-GCM 载荷加密")}
                    />
                  </div>
                </div>
              </div>
            </div>
          ) : null}

          {/* 分区 3：呼叫转发策略 */}
          <div className="divide-y divide-gray-200/70 rounded-xl border border-gray-200/80 bg-gray-50/60 dark:divide-white/10 dark:border-white/10 dark:bg-white/[0.03]">
            <div className="flex items-center justify-between gap-4 p-4">
              <div className="min-w-0">
                <div className="text-sm font-medium text-gray-800 dark:text-gray-100">
                  {t("网页拨号时自动呼通手机")}
                </div>
                <p className="mt-1 text-xs text-gray-500">
                  {t("开启后，在 VoCat 网页端点击拨号时同步呼叫手机 SIP 客户端接听语音。")}
                </p>
              </div>
              <Switch
                checked={form.autoBridgeOutbound}
                onChange={(autoBridgeOutbound) => patch({ autoBridgeOutbound })}
                ariaLabel={t("网页拨号时自动呼通手机")}
              />
            </div>

            <NotificationDeviceScope
              className="space-y-3 p-4 text-sm"
              value={form.deviceIds}
              devices={devices}
              failed={devicesFailed}
              onChange={(deviceIds) => patch({ deviceIds })}
              title={t("仅转发指定设备的来电")}
              hint={t("关闭时转发全部设备的 VoWiFi 与蜂窝来电。")}
            />
          </div>

          {/* 高级媒体设置（默认折叠） */}
          <div className="border-t border-gray-200 pt-4 dark:border-white/10">
            <button
              type="button"
              onClick={() => setShowAdvanced((v) => !v)}
              className="flex items-center gap-1.5 text-xs font-semibold text-gray-600 hover:text-gray-900 dark:text-gray-300 dark:hover:text-white"
            >
              {showAdvanced ? <ChevronUpRegular /> : <ChevronDownRegular />}
              {t("高级网络与 RTP 媒体设置")}
            </button>
            {showAdvanced ? (
              <div className="mt-4 grid grid-cols-1 gap-4 md:grid-cols-3">
                {isServer ? (
                  <div className="space-y-1">
                    <label className={LABEL_CLASS}>{t("监听绑定 IP（选填）")}</label>
                    <Input
                      value={form.listenAddress}
                      onChange={(e) => patch({ listenAddress: e.target.value })}
                      placeholder={t("留空监听全部网卡")}
                      className="font-mono"
                    />
                  </div>
                ) : null}
                <div className="space-y-1">
                  <label className={LABEL_CLASS}>{t("SIP 域名（选填）")}</label>
                  <Input
                    value={form.domain}
                    onChange={(e) => patch({ domain: e.target.value })}
                    placeholder={isServer ? "vocat" : (form.server || "sip.linphone.org")}
                    className="font-mono"
                  />
                </div>
                {!isServer ? (
                  <div className="space-y-1">
                    <label className={LABEL_CLASS}>{t("鉴权用户名（选填）")}</label>
                    <Input
                      value={form.authUsername}
                      onChange={(e) => patch({ authUsername: e.target.value })}
                      placeholder={form.username || t("默认同网关用户名")}
                      className="font-mono"
                    />
                  </div>
                ) : null}
                <div className="space-y-1">
                  <label className={LABEL_CLASS}>{t("注册刷新周期（秒）")}</label>
                  <Input
                    value={form.registerExpires}
                    onChange={(e) => patch({ registerExpires: e.target.value })}
                    placeholder="300"
                    className="font-mono"
                  />
                </div>
                <div className="space-y-1">
                  <label className={LABEL_CLASS}>{t("自定义 RTP 媒体 IP（选填）")}</label>
                  <Input
                    value={form.rtpIp}
                    onChange={(e) => patch({ rtpIp: e.target.value })}
                    placeholder={t("留空自动使用信令本机 IP")}
                    className="font-mono"
                  />
                </div>
                <div className="space-y-1">
                  <label className={LABEL_CLASS}>{t("RTP 最小端口（选填）")}</label>
                  <Input
                    value={form.rtpPortMin}
                    onChange={(e) => patch({ rtpPortMin: e.target.value })}
                    placeholder="10000"
                    className="font-mono"
                  />
                </div>
                <div className="space-y-1">
                  <label className={LABEL_CLASS}>{t("RTP 最大端口（选填）")}</label>
                  <Input
                    value={form.rtpPortMax}
                    onChange={(e) => patch({ rtpPortMax: e.target.value })}
                    placeholder="10100"
                    className="font-mono"
                  />
                </div>
              </div>
            ) : null}
          </div>

          <div className="flex items-start gap-2.5 rounded-xl border border-indigo-200/70 bg-indigo-50/60 p-3.5 text-xs leading-relaxed text-indigo-900 dark:border-indigo-500/20 dark:bg-indigo-500/10 dark:text-indigo-200">
            <InfoRegular className="mt-0.5 h-4 w-4 shrink-0" />
            <div className="space-y-1">
              {isServer ? (
                <>
                  <div>
                    <strong>{t("使用提示：")}</strong>
                    {t("在手机 SIP App（Linphone / Groundwire / Zoiper）新建第三方 SIP 账号：服务器填本机 IP/域名与上方端口（推荐 TCP 或 UDP），用户名与密码填上方配置的账号密码即可注册。")}
                  </div>
                  <div>
                    <strong>{t("直接拨号：")}</strong>
                    {t("注册成功后，直接在手机 SIP App 拨号盘输入对方手机号即可呼出；多卡设备可用「*1*手机号」「*2*手机号」指定第 N 张卡呼出。")}
                  </div>
                  <div>
                    <strong>{t("短信收发：")}</strong>
                    {t("在手机 SIP App 直接给对方手机号发消息即可通过 SIM 卡发送短信（多卡同样支持「*1*手机号」「*2*手机号」）；收到新短信时也会按发件人手机号实时推送到手机。")}
                  </div>
                  <div>
                    <strong>{t("多设备独立分机：")}</strong>
                    {t("可在「设备管理 -> 配置」为每个设备设置独立 SIP 分机号（如 1001、1002），手机端使用对应分机号与上方密码注册后，拨号、短信与来电将自动绑定到该设备。")}
                  </div>
                </>
              ) : (
                <>
                  <div>
                    <strong>{t("使用提示：")}</strong>
                    {t("准备两个免费 sip.linphone.org 账号，账号 A 登录 iOS Linphone，账号 B 填入上方配置。请在 iOS Linphone 设置中将「媒体加密」设为「无」或「可选」（SRTP 非强制），并确保宿主机防火墙允许 RTP UDP 出入站（若限制端口可在高级设置指定范围）。")}
                  </div>
                  <div>
                    <strong>{t("主动去电：")}</strong>
                    {t("在 Linphone 里给账号 B 发送手机号（多卡可发“设备名 手机号”，发送“设备”可查列表），VoCat 会自动拨号并回呼你手机；或直接呼叫账号 B 后按拨号盘输入“号码#”完成二次拨号。")}
                  </div>
                </>
              )}
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
