import { useCallback, useEffect, useState } from "react";
import {
  ArrowSyncRegular,
  BookContactsRegular,
  CheckmarkRegular,
  SearchRegular,
} from "@fluentui/react-icons";
import { api, apiMessage } from "../../api";
import { useI18n } from "../../lib/i18n";
import { phoneRiskBadgeClass } from "../../lib/phonebook";
import type { PhoneLookupInfo, PhonebookSettingsStatus } from "../../types";
import { PeerAvatar } from "../PeerAvatar";
import { Button } from "../ui/Button";
import { Input } from "../ui/Input";
import { Select } from "../ui/Select";
import { Switch } from "../ui/Switch";
import { message } from "../ui/message";
import { CardDecor, CardIcon, CardTitle } from "./Cards";

function formatUnix(ts: number, emptyText: string): string {
  if (!ts) return emptyText;
  return new Date(ts * 1000).toLocaleString();
}

export function PhonebookCard() {
  const { t } = useI18n();
  const [loading, setLoading] = useState(true);
  const [data, setData] = useState<PhonebookSettingsStatus | null>(null);
  const [autoUpdate, setAutoUpdate] = useState(true);
  const [intervalHours, setIntervalHours] = useState(168);
  const [mirrorUrl, setMirrorUrl] = useState("");
  const [datUrl, setDatUrl] = useState("");
  const [onlineEnabled, setOnlineEnabled] = useState(true);
  const [onlineTimeoutMs, setOnlineTimeoutMs] = useState(3000);
  const [saving, setSaving] = useState(false);
  const [updating, setUpdating] = useState(false);

  const [testNumber, setTestNumber] = useState("");
  const [testOnline, setTestOnline] = useState(true);
  const [testing, setTesting] = useState(false);
  const [testResult, setTestResult] = useState<{
    number: string;
    matched: boolean;
    info: PhoneLookupInfo | null;
  } | null>(null);

  const applyData = useCallback((d: PhonebookSettingsStatus) => {
    setData(d);
    setAutoUpdate(d.autoUpdate);
    setIntervalHours(d.intervalHours || 168);
    setMirrorUrl(d.mirrorUrl || "");
    setDatUrl(d.datUrl || "");
    setOnlineEnabled(d.onlineEnabled ?? true);
    setOnlineTimeoutMs(d.onlineTimeoutMs || 3000);
  }, []);

  useEffect(() => {
    void api<PhonebookSettingsStatus>("/settings/phonebook")
      .then(applyData)
      .catch((e) => message.error(apiMessage(e)))
      .finally(() => setLoading(false));
  }, [applyData]);

  const onSave = async () => {
    setSaving(true);
    try {
      const next = await api<PhonebookSettingsStatus>("/settings/phonebook", {
        method: "PUT",
        body: {
          autoUpdate,
          intervalHours,
          repo: data?.repo || "metowolf/vCards",
          mirrorUrl,
          datUrl,
          onlineEnabled,
          onlineTimeoutMs,
        },
      });
      applyData(next);
      message.success(t("号码识别与黄页配置已保存"));
    } catch (e) {
      message.error(apiMessage(e));
    } finally {
      setSaving(false);
    }
  };

  const onCheckUpdate = async () => {
    setUpdating(true);
    try {
      const next = await api<PhonebookSettingsStatus>("/settings/phonebook/update", {
        method: "POST",
        body: { force: false },
      });
      applyData(next);
      if (next.updated) {
        const parts: string[] = [];
        if (next.revision) parts.push(`黄页 ${next.revision}（${next.orgCount} 机构 / ${next.logoCount} 头像）`);
        if (next.datUpdated && next.datLoaded) parts.push(`phone.dat ${next.datVersion}（${next.datPrefixCount} 号段）`);
        message.success(parts.length ? `已更新：${parts.join("，")}` : t("号库已更新"));
      } else {
        message.info(`当前已是最新版本（黄页 ${next.revision || "内置"}，归属地 ${next.datVersion || "未下载"}）`);
      }
    } catch (e) {
      message.error(apiMessage(e));
    } finally {
      setUpdating(false);
    }
  };

  const onLookupTest = async () => {
    const num = testNumber.trim();
    if (!num) {
      message.warning(t("请输入要查询的号码"));
      return;
    }
    setTesting(true);
    try {
      const params = new URLSearchParams({
        number: num,
        online: testOnline ? "1" : "0",
        refresh: testOnline ? "1" : "0",
      });
      const res = await api<{
        number: string;
        matched: boolean;
        info: PhoneLookupInfo | null;
      }>(`/phonebook/lookup?${params.toString()}`);
      setTestResult(res);
      void api<PhonebookSettingsStatus>("/settings/phonebook").then(applyData).catch(() => {});
    } catch (e) {
      message.error(apiMessage(e));
    } finally {
      setTesting(false);
    }
  };

  return (
    <div className="ui-card group relative overflow-hidden p-8 lg:col-span-2">
      <CardDecor />
      <div className="relative z-10 mb-6 flex flex-col gap-4 sm:flex-row sm:items-center sm:justify-between">
        <div className="flex items-center gap-3">
          <CardIcon>
            <BookContactsRegular className="text-[24px]" />
          </CardIcon>
          <CardTitle
            title={t("号码识别、离线归属地与黄页库")}
            subtitle={t("整合 phone.dat 离线归属地、metowolf/vCards 黄页头像，以及腾讯/360/tmini 在线众包标记")}
          />
        </div>
        {data ? (
          <div className="flex flex-wrap items-center gap-4">
            <div className="flex items-center gap-2">
              <Switch checked={onlineEnabled} onChange={setOnlineEnabled} />
              <span className="text-sm font-medium text-gray-700 dark:text-gray-200">{t("在线众包标记")}</span>
            </div>
            <div className="flex items-center gap-2">
              <Switch checked={autoUpdate} onChange={setAutoUpdate} />
              <span className="text-sm font-medium text-gray-700 dark:text-gray-200">{t("定期自动更新")}</span>
            </div>
          </div>
        ) : null}
      </div>

      {loading || !data ? (
        <div className="py-6 text-sm text-gray-500">{t("正在加载配置…")}</div>
      ) : (
        <div className="relative z-10 space-y-5">
          <div className="grid grid-cols-2 gap-3 rounded-xl bg-gray-50/80 p-4 text-xs dark:bg-white/[0.04] sm:grid-cols-4">
            <div>
              <div className="text-gray-400">{t("黄页 / 头像")}</div>
              <div className="mt-1 font-mono font-semibold text-gray-800 dark:text-gray-100">
                {data.revision || "--"} {data.usingLocal ? "(热更新)" : "(内置)"}
              </div>
              <div className="mt-0.5 text-[11px] text-gray-500 dark:text-gray-400">
                {data.orgCount} 机构 · {data.logoCount} 头像
              </div>
            </div>
            <div>
              <div className="text-gray-400">{t("离线归属地 (phone.dat)")}</div>
              <div className="mt-1 font-mono font-semibold text-gray-800 dark:text-gray-100">
                {data.datLoaded ? `v${data.datVersion}` : t("待下载")}
              </div>
              <div className="mt-0.5 text-[11px] text-gray-500 dark:text-gray-400">
                {data.datLoaded ? `${data.datPrefixCount.toLocaleString()} 号段` : t("点击检查更新或自动补全")}
              </div>
            </div>
            <div>
              <div className="text-gray-400">{t("众包缓存")}</div>
              <div className="mt-1 font-semibold text-gray-800 dark:text-gray-100">
                {data.onlineCacheCount ?? 0} 条
              </div>
              <div className="mt-0.5 text-[11px] text-gray-500 dark:text-gray-400">
                {onlineEnabled ? t("腾讯 / 360 / tmini 已启用") : t("仅离线识别")}
              </div>
            </div>
            <div>
              <div className="text-gray-400">{t("上次检查")}</div>
              <div className="mt-1 truncate text-gray-700 dark:text-gray-200">
                {formatUnix(data.lastCheckedAt, t("尚未检查"))}
              </div>
            </div>
          </div>

          {data.lastError ? (
            <div className="rounded-xl border border-amber-200 bg-amber-50/80 px-4 py-3 text-xs text-amber-800 dark:border-amber-500/30 dark:bg-amber-500/10 dark:text-amber-200">
              最近更新检查失败：{data.lastError}
            </div>
          ) : null}

          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
            <div className="space-y-1.5">
              <label className="text-xs font-semibold text-gray-600 dark:text-gray-300">{t("自动检查周期")}</label>
              <Select
                value={String(intervalHours)}
                onChange={(val) => setIntervalHours(Number(val))}
                options={[
                  { value: "24", label: "每天检查一次" },
                  { value: "72", label: "每 3 天检查一次" },
                  { value: "168", label: "每周检查一次（推荐）" },
                  { value: "720", label: "每月检查一次" },
                ]}
              />
            </div>
            <div className="space-y-1.5">
              <label className="text-xs font-semibold text-gray-600 dark:text-gray-300">{t("众包查询超时")}</label>
              <Select
                value={String(onlineTimeoutMs)}
                onChange={(val) => setOnlineTimeoutMs(Number(val))}
                options={[
                  { value: "1500", label: "1.5 秒（极速）" },
                  { value: "3000", label: "3 秒（推荐）" },
                  { value: "5000", label: "5 秒（弱网兜底）" },
                ]}
              />
            </div>
            <div className="space-y-1.5">
              <label className="text-xs font-semibold text-gray-600 dark:text-gray-300">
                GitHub 下载加速前缀（可选）
              </label>
              <Input
                value={mirrorUrl}
                onChange={(e) => setMirrorUrl(e.target.value)}
                placeholder="例如 https://ghfast.top（留空直连）"
              />
            </div>
            <div className="space-y-1.5">
              <label className="text-xs font-semibold text-gray-600 dark:text-gray-300">
                phone.dat 下载地址（可选）
              </label>
              <Input
                value={datUrl}
                onChange={(e) => setDatUrl(e.target.value)}
                placeholder="默认 pangongzi/phone"
              />
            </div>
          </div>

          <div className="flex flex-wrap items-center justify-between gap-3 pt-1">
            <div className="text-xs text-gray-400">
              {t("上次更新")}：{formatUnix(data.lastUpdatedAt, t("沿用内置库"))}
            </div>
            <div className="flex items-center gap-2">
              <Button
                variant="default"
                loading={updating}
                icon={<ArrowSyncRegular />}
                onClick={() => void onCheckUpdate()}
              >
                {t("立即检查更新")}
              </Button>
              <Button
                variant="primary"
                loading={saving}
                icon={<CheckmarkRegular />}
                onClick={() => void onSave()}
                className="!border-0"
              >
                {t("保存设置")}
              </Button>
            </div>
          </div>

          <div className="border-t border-gray-100 pt-4 dark:border-white/10">
            <div className="mb-2.5 flex flex-wrap items-center justify-between gap-2">
              <span className="text-xs font-semibold text-gray-700 dark:text-gray-200">
                {t("号码识别测试（归属地 / 黄页 / 众包标记）")}
              </span>
              <label className="flex cursor-pointer items-center gap-2 text-xs text-gray-500 dark:text-gray-400">
                <Switch checked={testOnline} onChange={setTestOnline} />
                <span>{t("同时联网查众包")}</span>
              </label>
            </div>
            <div className="flex gap-2">
              <Input
                value={testNumber}
                onChange={(e) => setTestNumber(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter") void onLookupTest();
                }}
                placeholder={t("输入手机号、固话（如 020-12345678）或客服号（如 95338）")}
                className="flex-1"
              />
              <Button
                variant="default"
                loading={testing}
                icon={<SearchRegular />}
                onClick={() => void onLookupTest()}
              >
                {t("查询")}
              </Button>
            </div>

            {testResult ? (
              <div className="mt-3 rounded-xl bg-gray-50/80 p-3.5 text-xs dark:bg-white/[0.04]">
                {!testResult.matched || !testResult.info ? (
                  <div className="text-gray-500 dark:text-gray-400">
                    未识别到号码 <span className="font-mono">{testResult.number}</span> 的归属或标记信息。
                  </div>
                ) : (
                  <div className="space-y-2">
                    <div className="flex flex-wrap items-center gap-2.5">
                      {testResult.info.avatarUrl ? (
                        <PeerAvatar
                          avatarUrl={testResult.info.avatarUrl}
                          alt={testResult.info.name || testResult.number}
                          sizeClass="h-9 w-9"
                          fallback={null}
                        />
                      ) : null}
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="font-mono font-semibold text-gray-900 dark:text-white">
                            {testResult.info.number || testResult.number}
                          </span>
                          {testResult.info.verdict ? (
                            <span
                              className={`rounded-full px-2 py-0.5 text-[11px] font-medium ${phoneRiskBadgeClass(testResult.info.risk)}`}
                            >
                              {testResult.info.verdict}
                            </span>
                          ) : null}
                          {testResult.info.tag ? (
                            <span className="text-gray-600 dark:text-gray-300">{testResult.info.tag}</span>
                          ) : null}
                        </div>
                        <div className="mt-1 flex flex-wrap gap-x-3 gap-y-0.5 text-[11px] text-gray-500 dark:text-gray-400">
                          {testResult.info.region ? <span>归属地：{testResult.info.region}</span> : null}
                          {testResult.info.carrier ? <span>运营商：{testResult.info.carrier}</span> : null}
                          {testResult.info.areaCode ? <span>区号：{testResult.info.areaCode}</span> : null}
                          {testResult.info.zip ? <span>邮编：{testResult.info.zip}</span> : null}
                        </div>
                      </div>
                    </div>
                    {testResult.info.reasons?.length ? (
                      <div className="text-[11px] text-gray-500 dark:text-gray-400">
                        依据：{testResult.info.reasons.join("；")}
                      </div>
                    ) : null}
                    {testResult.info.online ? (
                      <div className="flex flex-wrap gap-x-4 gap-y-1 border-t border-gray-200/70 pt-2 text-[11px] text-gray-500 dark:border-white/10 dark:text-gray-400">
                        {testResult.info.online.tencentNote || testResult.info.online.tencentText ? (
                          <span>
                            腾讯：{[testResult.info.online.tencentNote, testResult.info.online.tencentText].filter(Boolean).join(" / ")}
                          </span>
                        ) : null}
                        {testResult.info.online.tmini?.text ? (
                          <span>tmini：{testResult.info.online.tmini.text}</span>
                        ) : null}
                        {testResult.info.online.area360?.province ? (
                          <span>
                            360：{testResult.info.online.area360.province} {testResult.info.online.area360.city} {testResult.info.online.area360.sp}
                          </span>
                        ) : null}
                      </div>
                    ) : null}
                  </div>
                )}
              </div>
            ) : null}
          </div>
        </div>
      )}
    </div>
  );
}
