import { useCallback, useEffect, useMemo, useRef, useState, type PointerEvent, type UIEvent } from "react";
import { useSearchParams } from "react-router-dom";
import { ArrowDownloadRegular, ArrowSyncRegular, ComposeRegular, DeleteRegular, FilterRegular } from "@fluentui/react-icons";
import { Popover } from "@heroui/react";
import { SmsExportModal } from "../components/sms/SmsExportModal";
import { categoryStyle } from "../lib/smsCategories";
import { ApiError, api, apiMessage } from "../api";
import { Button, ErrorState, Modal, Select, Spinner, confirmDialog, message } from "../components/ui";
import { copyText } from "../components/settings/controls";
import { usePolling } from "../lib/usePolling";
import { cx } from "../lib/utils";
import type { ClassifierSettings, ClassifyLogItem, DeviceListItem, SMSMessage } from "../types";
import { sourceLabel } from "../lib/smsCategories";
import {
  analyzeSmsEncoding,
  deriveThread,
  groupMessagesByDay,
  sortMessages,
  sortThreads,
  type SmsActionTarget,
  type SmsThread,
} from "../components/sms/smsText";
import {
  SUBSCRIPTION_ACCENTS,
  buildIccidPhoneLookup,
  collectSubscriptionOptions,
  filterThreadsBySubscriptionAndQuery,
  resolveThreadHeaderMeta,
  resolveThreadSubscription,
  shouldShowSubscriptionBar,
} from "../components/sms/smsSubscription";
import {
  deleteMessage,
  deleteThread,
  getMessageClassification,
  getThread,
  listContacts,
  listSmsDevices,
  sendSms,
  updateMessageCategory,
  type DeleteThreadQuery,
  type SmsSendResult,
  type ThreadQuery,
} from "../components/sms/smsApi";
import { ContactList, type CategoryFilterOption } from "../components/sms/ContactList";
import { ThreadPanel } from "../components/sms/ThreadPanel";
import { tf, tl, useI18n } from "../lib/i18n";

const THREAD_PAGE = 80;
const MOBILE_BREAKPOINT = 980;

interface LoadError {
  message: string;
  status?: number;
}

interface DeviceFilterOption {
  id: string;
  label: string;
  phone?: string;
  healthy: boolean;
}

function toLoadError(e: unknown): LoadError {
  if (e instanceof ApiError) return { message: e.message, status: e.status };
  if (e instanceof Error) return { message: e.message };
  return { message: tl("加载失败") };
}

function showSmsSendOutcome(result: SmsSendResult) {
  const accepted = Number(result.partsAccepted || 0);
  const total = Number(result.partsTotal || 0);
  switch (result.outcome) {
    case "delivered":
      message.success("短信已确认送达");
      return;
    case "accepted_unconfirmed":
      // Keep the user-facing result identical across cellular AT (EC20) and
      // VoWiFi IMS (410). The transport remains available in the API response
      // for diagnostics, but it must not change the meaning shown to users.
      message.info("模块已接受短信提交，但尚未收到运营商送达确认", 5000);
      return;
    case "partial":
      message.warning(`短信仅有 ${accepted}/${total} 段被接受，不能判定为发送成功`, 5000);
      return;
    default:
      message.error("短信未被模块或 IMS 接受");
  }
}

export default function SmsPage() {
  const { t, lang } = useI18n();
  const [searchParams, setSearchParams] = useSearchParams();

  const [devices, setDevices] = useState<DeviceListItem[]>([]);
  const [devicesError, setDevicesError] = useState<LoadError | null>(null);
  const [devicesOkAt, setDevicesOkAt] = useState<number | null>(null);
  const [contacts, setContacts] = useState<SmsThread[]>([]);
  const [contactsLoading, setContactsLoading] = useState(false);
  const [contactsError, setContactsError] = useState<LoadError | null>(null);
  const [contactsOkAt, setContactsOkAt] = useState<number | null>(null);
  const [selectedDevice, setSelectedDevice] = useState<string>(() => searchParams.get("device") || "all");
  const [selectedSubscription, setSelectedSubscription] = useState<string>(() => searchParams.get("phone") || "all");
  const [selectedKey, setSelectedKey] = useState<string>(() => searchParams.get("contact") || "");
  const [searchQuery, setSearchQuery] = useState("");
  const [messages, setMessages] = useState<SMSMessage[]>([]);
  const [messagesLoading, setMessagesLoading] = useState(false);
  const [hasMore, setHasMore] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [sending, setSending] = useState(false);
  const [newSmsOpen, setNewSmsOpen] = useState(false);
  const [exportOpen, setExportOpen] = useState(false);
  const [newSmsDevice, setNewSmsDevice] = useState("");
  const [newSmsPhone, setNewSmsPhone] = useState("");
  const [composer, setComposer] = useState("");
  const [deletingMessageId, setDeletingMessageId] = useState<number | null>(null);
  const [deletingThreadKey, setDeletingThreadKey] = useState<string | null>(null);
  const [selectedCategory, setSelectedCategory] = useState<string>("all");
  const [categoryNames, setCategoryNames] = useState<string[]>([
    "验证码", "账单交易", "快递物流", "营销推广", "推销骚扰", "运营商", "通知提醒", "个人消息", "其他",
  ]);
  const [inspectMsg, setInspectMsg] = useState<SMSMessage | null>(null);
  const [inspectLogs, setInspectLogs] = useState<ClassifyLogItem[]>([]);
  const [inspectLoading, setInspectLoading] = useState(false);
  const [actionTarget, setActionTarget] = useState<SmsActionTarget | null>(null);
  const [actionSheetOpen, setActionSheetOpen] = useState(false);
  const [canHover, setCanHover] = useState(false);
  const [width, setWidth] = useState(0);

  // Refs mirroring the values read inside async flows (avoid stale closures).
  const deviceRef = useRef(selectedDevice);
  const subscriptionRef = useRef(selectedSubscription);
  const keyRef = useRef(selectedKey);
  const contactsRef = useRef(contacts);
  const messagesRef = useRef(messages);
  const hasMoreRef = useRef(hasMore);
  const loadingMoreRef = useRef(loadingMore);
  const contactsLoadingRef = useRef(contactsLoading);
  const messagesLoadingRef = useRef(messagesLoading);
  const searchRef = useRef(searchQuery);
  const isMobileRef = useRef(false);

  const pageRef = useRef<HTMLDivElement | null>(null);
  const detailRef = useRef<HTMLDivElement | null>(null);
  const composerRef = useRef<HTMLTextAreaElement | null>(null);
  const deviceReqId = useRef(0);
  const contactReqId = useRef(0);
  const threadReqId = useRef(0);
  const lpTimer = useRef<number | null>(null);
  const lpStart = useRef({ x: 0, y: 0 });

  const isMobile = width > 0 && width < MOBILE_BREAKPOINT;
  const isDesktop = !isMobile;
  const showContactColumn = isDesktop || (!selectedKey && !newSmsOpen);
  const showDetailColumn = isDesktop || !!selectedKey || newSmsOpen;

  useEffect(() => {
    const active = isMobile && (!!selectedKey || newSmsOpen);
    window.dispatchEvent(new CustomEvent("vocat:sms-fullscreen", { detail: active }));
    return () => {
      window.dispatchEvent(new CustomEvent("vocat:sms-fullscreen", { detail: false }));
    };
  }, [isMobile, selectedKey, newSmsOpen]);

  // Setter helpers keep state and its mirror ref in sync immediately.
  const setDevice = (d: string) => { deviceRef.current = d; setSelectedDevice(d); };
  const setSubscription = (s: string) => { subscriptionRef.current = s; setSelectedSubscription(s); };
  const setKey = (k: string) => { keyRef.current = k; setSelectedKey(k); };
  const setContactsState = (c: SmsThread[]) => { contactsRef.current = c; setContacts(c); };
  const setMessagesState = (m: SMSMessage[]) => { messagesRef.current = m; setMessages(m); };
  const setHasMoreState = (h: boolean) => { hasMoreRef.current = h; setHasMore(h); };
  const setSearch = (q: string) => { searchRef.current = q; setSearchQuery(q); };
  const setLoadingMoreState = (v: boolean) => { loadingMoreRef.current = v; setLoadingMore(v); };
  const setContactsLoadingState = (v: boolean) => { contactsLoadingRef.current = v; setContactsLoading(v); };
  const setMessagesLoadingState = (v: boolean) => { messagesLoadingRef.current = v; setMessagesLoading(v); };

  // Opening a thread prompts the backend (handleSMSThread GET) to flip those
  // inbound messages to is_read, so clear the unread badge locally right away.
  // The next /sms/contacts poll reconfirms the authoritative server state.
  const markRead = (key: string) => {
    setContactsState(contactsRef.current.map((t) => (t.key === key && t.unread ? { ...t, unread: false } : t)));
  };

  const iccidPhoneLookup = useMemo(() => buildIccidPhoneLookup(contacts), [contacts]);
  const subscriptionOptions = useMemo(
    () => collectSubscriptionOptions(contacts, t("未识别号码"), iccidPhoneLookup),
    [contacts, iccidPhoneLookup, t],
  );
  const showSubscriptionBar = useMemo(
    () => shouldShowSubscriptionBar(subscriptionOptions, selectedSubscription),
    [subscriptionOptions, selectedSubscription],
  );
  const categoryOptions = useMemo<CategoryFilterOption[]>(() => {
    const counts = new Map<string, number>();
    let unclassified = 0;
    for (const c of contacts) {
      if (c.lastCategory) counts.set(c.lastCategory, (counts.get(c.lastCategory) || 0) + 1);
      else unclassified++;
    }
    const opts: CategoryFilterOption[] = [{ id: "all", label: t("全部"), count: contacts.length }];
    for (const [cat, count] of counts.entries()) {
      opts.push({ id: cat, label: cat, count });
    }
    if (unclassified > 0) {
      opts.push({ id: "unclassified", label: t("待分类"), count: unclassified });
    }
    return opts;
  }, [contacts, t]);
  const filteredContacts = useMemo(() => {
    const base = filterThreadsBySubscriptionAndQuery(contacts, selectedSubscription, searchQuery, iccidPhoneLookup);
    if (selectedCategory === "all") return base;
    if (selectedCategory === "unclassified") return base.filter((t) => !t.lastCategory);
    return base.filter((t) => t.lastCategory === selectedCategory);
  }, [contacts, selectedSubscription, selectedCategory, searchQuery, iccidPhoneLookup]);
  const activeThread = useMemo(() => contacts.find((t) => t.key === selectedKey) || null, [contacts, selectedKey]);
  const threadHeaderMeta = useMemo(
    () => resolveThreadHeaderMeta({ activeThread, selectedDevice, devices, iccidPhoneLookup }),
    [activeThread, selectedDevice, devices, iccidPhoneLookup],
  );
  const groups = useMemo(() => groupMessagesByDay(messages), [messages]);
  const composerInfo = useMemo(() => analyzeSmsEncoding(composer), [composer]);
  const composerLength = useMemo(() => Array.from(composer || "").length, [composer]);
  const deviceFilters = useMemo<DeviceFilterOption[]>(
    () => [
      { id: "all", label: t("全部设备"), healthy: true },
      ...devices.map((d) => ({
        id: d.id,
        label: d.name || d.id,
        phone: d.modem?.phoneNumber || d.vowifiRuntime?.localPhone || (d.modem?.iccid ? iccidPhoneLookup.get(d.modem.iccid) : "") || "",
        healthy: !!d.running && (d.controlOnline ?? d.healthy) === true,
      })),
    ],
    [devices, iccidPhoneLookup, t],
  );
  const deviceSelectOptions = useMemo(
    () =>
      deviceFilters.map((o) => ({
        value: o.id,
        label: o.id === "all" ? (
          o.label
        ) : (
          <span className="flex min-w-0 items-center gap-1.5">
            <span className={cx("size-1.5 shrink-0 rounded-full", o.healthy ? "bg-success" : "bg-default-400")} />
            <span className="truncate font-medium">{o.label}</span>
            {o.phone ? <span className="shrink-0 text-xs text-muted tabular-nums">{o.phone}</span> : null}
          </span>
        ),
      })),
    [deviceFilters],
  );
  const composeDeviceOptions = useMemo(
    () =>
      devices.map((d) => {
        const name = d.name || d.id;
        const phone = d.modem?.phoneNumber || d.vowifiRuntime?.localPhone || (d.modem?.iccid ? iccidPhoneLookup.get(d.modem.iccid) : "") || "";
        return {
          value: d.id,
          label: phone ? `${name} · ${phone}` : name,
        };
      }),
    [devices, iccidPhoneLookup],
  );

  const isUnread = (t: SmsThread) => t.unread;

  const syncQuery = useCallback(
    (device: string, contactKey: string, subscription: string = subscriptionRef.current) => {
      setSearchParams(
        (prev) => {
          const p = new URLSearchParams(prev);
          if (device && device !== "all") p.set("device", device);
          else p.delete("device");
          if (subscription && subscription !== "all") p.set("phone", subscription);
          else p.delete("phone");
          if (contactKey) p.set("contact", contactKey);
          else p.delete("contact");
          return p;
        },
        { replace: true },
      );
    },
    [setSearchParams],
  );

  useEffect(() => {
    void api<ClassifierSettings>("/settings/classifier")
      .then((res) => {
        if (Array.isArray(res.categories) && res.categories.length > 0) {
          setCategoryNames(res.categories.map((c) => c.name));
        }
      })
      .catch(() => {});
  }, []);

  const handleInspectClassification = useCallback(async (m: SMSMessage) => {
    setInspectMsg(m);
    setInspectLogs([]);
    setInspectLoading(true);
    try {
      const res = await getMessageClassification(m.id);
      setInspectLogs(res.items || []);
    } catch (e) {
      message.error(apiMessage(e));
    } finally {
      setInspectLoading(false);
    }
  }, []);

  const handleCopyCode = useCallback(async (code: string) => {
    await copyText(code, `已复制验证码：${code}`);
  }, []);

  const scrollToBottomNow = useCallback(() => {
    const scroll = () => {
      const el = detailRef.current;
      if (el) el.scrollTop = el.scrollHeight;
    };
    requestAnimationFrame(() => {
      scroll();
      window.setTimeout(scroll, 150);
    });
  }, []);

  const clearLongPress = useCallback(() => {
    if (lpTimer.current != null) {
      window.clearTimeout(lpTimer.current);
      lpTimer.current = null;
    }
  }, []);

  const startLongPress = useCallback(
    (target: SmsActionTarget, e: PointerEvent) => {
      if (!isMobileRef.current || e.pointerType === "mouse") return;
      clearLongPress();
      lpStart.current = { x: e.clientX, y: e.clientY };
      lpTimer.current = window.setTimeout(() => {
        lpTimer.current = null;
        setActionTarget(target);
        setActionSheetOpen(true);
        if (typeof navigator !== "undefined" && typeof navigator.vibrate === "function") navigator.vibrate(20);
      }, 450);
    },
    [clearLongPress],
  );

  const moveLongPress = useCallback(
    (e: PointerEvent) => {
      if (
        lpTimer.current != null &&
        (Math.abs(e.clientX - lpStart.current.x) > 10 || Math.abs(e.clientY - lpStart.current.y) > 10)
      ) {
        clearLongPress();
      }
    },
    [clearLongPress],
  );

  const onThreadPointerDown = useCallback(
    (t: SmsThread, e: PointerEvent) => startLongPress({ type: "thread", thread: t }, e),
    [startLongPress],
  );
  const onMsgPointerDown = useCallback(
    (m: SMSMessage, e: PointerEvent) => startLongPress({ type: "message", message: m }, e),
    [startLongPress],
  );

  const loadDevices = useCallback(async (): Promise<boolean> => {
    const id = ++deviceReqId.current;
    setDevicesError(null);
    try {
      const list = await listSmsDevices();
      if (id !== deviceReqId.current) return false;
      setDevices(list);
      setDevicesOkAt(Date.now());
      if (deviceRef.current !== "all" && !list.some((d) => d.id === deviceRef.current)) {
        setDevice("all");
        setSubscription("all");
        setKey("");
        setMessagesState([]);
        setHasMoreState(false);
        syncQuery("all", "", "all");
      }
      return true;
    } catch (e) {
      if (id !== deviceReqId.current) return false;
      setDevicesError(toLoadError(e));
      return false;
    }
  }, [syncQuery]);

  const loadContacts = useCallback(async (device: string, silent: boolean): Promise<SmsThread[] | null> => {
    const id = ++contactReqId.current;
    if (!silent) setContactsLoadingState(true);
    setContactsError(null);
    try {
      const raw = await listContacts(device);
      if (id !== contactReqId.current) return null;
      const threads = sortThreads(raw.map(deriveThread));
      setContactsState(threads);
      setContactsOkAt(Date.now());
      return threads;
    } catch (e) {
      if (id !== contactReqId.current) return null;
      setContactsError(toLoadError(e));
      return null;
    } finally {
      if (id === contactReqId.current && !silent) setContactsLoadingState(false);
    }
  }, []);

  const handleChangeCategory = useCallback(async (m: SMSMessage, category: string) => {
    try {
      const updated = await updateMessageCategory(m.id, category);
      setMessagesState(messagesRef.current.map((item) => (item.id === m.id ? { ...item, ...updated } : item)));
      void loadContacts(deviceRef.current, true);
      message.success(`已修改分类为「${category}」`);
    } catch (e) {
      message.error(apiMessage(e));
    }
  }, [loadContacts]);

  const loadThreadFor = useCallback(async (thread: SmsThread | null, device: string, silent: boolean): Promise<boolean> => {
    if (!thread) {
      setMessagesState([]);
      setHasMoreState(false);
      return false;
    }
    const id = ++threadReqId.current;
    if (!silent) setMessagesLoadingState(true);
    const query: ThreadQuery = { peer: thread.peer, limit: THREAD_PAGE };
    if (device !== "all") query.deviceId = device;
    else {
      query.modemImei = thread.modemImei;
    }
		if (thread.iccid) query.iccid = thread.iccid;
		else query.imsi = thread.imsi;
    try {
      const list = sortMessages(await getThread(query));
      if (id !== threadReqId.current) return false;
      setMessagesState(list);
      setHasMoreState(list.length === THREAD_PAGE);
      return true;
    } catch (e) {
      if (id !== threadReqId.current) return false;
      setContactsError(toLoadError(e));
      return false;
    } finally {
      if (id === threadReqId.current && !silent) setMessagesLoadingState(false);
    }
  }, []);

  const selectContact = useCallback(
    async (key: string, opts: { syncRoute?: boolean; silent?: boolean; scrollToBottom?: boolean } = {}) => {
      const { syncRoute = true, silent = false, scrollToBottom = true } = opts;
      if (!key) return;
      setKey(key);
      if (syncRoute) syncQuery(deviceRef.current, key);
      const thread = contactsRef.current.find((t) => t.key === key) || null;
      if (!thread) {
        setMessagesState([]);
        setHasMoreState(false);
        return;
      }
      const ok = await loadThreadFor(thread, deviceRef.current, silent);
      if (ok) {
        markRead(thread.key);
        if (scrollToBottom) scrollToBottomNow();
      }
    },
    [loadThreadFor, syncQuery, scrollToBottomNow],
  );

  const resolveSelection = useCallback(
    async (
      device: string,
      contactsList: SmsThread[],
      opts: { syncRoute?: boolean; silent?: boolean; scrollToBottom?: boolean } = {},
    ) => {
      const { silent = false, scrollToBottom = false } = opts;
      const active = (keyRef.current && contactsList.find((t) => t.key === keyRef.current)) || null;
      if (active) {
        const ok = await loadThreadFor(active, device, silent);
        if (ok) {
          markRead(active.key);
          if (scrollToBottom) scrollToBottomNow();
        }
        return;
      }
      setMessagesState([]);
      setHasMoreState(false);
    },
    [loadThreadFor, scrollToBottomNow],
  );

  const clearSelection = useCallback(
    (syncRoute: boolean) => {
      setKey("");
      setMessagesState([]);
      setHasMoreState(false);
      setMessagesLoadingState(false);
      if (syncRoute) syncQuery(deviceRef.current, "");
    },
    [syncQuery],
  );

  const selectSubscription = useCallback(
    (raw: string) => {
      const next = String(raw || "all").trim() || "all";
      setSubscription(next);
      const current = contactsRef.current.find((t) => t.key === keyRef.current) || null;
      if (next !== "all" && current) {
        const lookup = buildIccidPhoneLookup(contactsRef.current);
        if (resolveThreadSubscription(current, lookup).id !== next) {
          setKey("");
          setMessagesState([]);
          setHasMoreState(false);
          setMessagesLoadingState(false);
          syncQuery(deviceRef.current, "", next);
          return;
        }
      }
      syncQuery(deviceRef.current, keyRef.current, next);
    },
    [syncQuery],
  );

  const selectDevice = useCallback(
    async (raw: string) => {
      const device = String(raw || "all").trim() || "all";
      setDevice(device);
      setSubscription("all");
      setKey("");
      setMessagesState([]);
      setHasMoreState(false);
      setMessagesLoadingState(false);
      syncQuery(device, "", "all");
      const contactsList = await loadContacts(device, false);
      if (contactsList && deviceRef.current === device) {
        await resolveSelection(device, contactsList, { syncRoute: false, silent: false, scrollToBottom: false });
      }
    },
    [loadContacts, resolveSelection, syncQuery],
  );

  const refreshCurrent = useCallback(
    async (silent: boolean) => {
      const contactsList = await loadContacts(deviceRef.current, silent);
      if (contactsList) {
        await resolveSelection(deviceRef.current, contactsList, { syncRoute: false, silent, scrollToBottom: !silent });
      }
    },
    [loadContacts, resolveSelection],
  );

  const refreshAll = useCallback(async () => {
    await loadDevices();
    await refreshCurrent(false);
  }, [loadDevices, refreshCurrent]);

  const pollRefresh = useCallback(async () => {
    if (contactsLoadingRef.current || messagesLoadingRef.current || loadingMoreRef.current) return;
    try {
      await refreshCurrent(true);
    } catch {
      /* ignore */
    }
  }, [refreshCurrent]);
  usePolling(pollRefresh, 5000, false);

  const loadMore = useCallback(async () => {
    const device = deviceRef.current;
    const thread = contactsRef.current.find((t) => t.key === keyRef.current) || null;
    if (!thread || !hasMoreRef.current || loadingMoreRef.current || messagesRef.current.length === 0) return;
    const el = detailRef.current;
    const prevTop = el?.scrollTop || 0;
    const prevHeight = el?.scrollHeight || 0;
    setLoadingMoreState(true);
    try {
      const oldest = messagesRef.current[0];
      const query: ThreadQuery = { peer: thread.peer, limit: THREAD_PAGE, beforeTs: oldest.timestamp, beforeId: oldest.id };
      if (device !== "all") query.deviceId = device;
      else {
        query.modemImei = thread.modemImei;
      }
			if (thread.iccid) query.iccid = thread.iccid;
			else query.imsi = thread.imsi;
      const older = sortMessages(await getThread(query));
      setMessagesState([...older, ...messagesRef.current]);
      setHasMoreState(older.length === THREAD_PAGE);
      requestAnimationFrame(() => {
        const el2 = detailRef.current;
        if (!el2) return;
        el2.scrollTop = prevTop + Math.max(0, el2.scrollHeight - prevHeight);
      });
    } catch {
      /* ignore */
    } finally {
      setLoadingMoreState(false);
    }
  }, []);

  const onDetailScroll = useCallback(
    (e: UIEvent<HTMLDivElement>) => {
      clearLongPress();
      if (e.currentTarget.scrollTop <= 80) void loadMore();
    },
    [loadMore, clearLongPress],
  );

  const sendReply = useCallback(async () => {
    const thread = contactsRef.current.find((t) => t.key === keyRef.current) || null;
    if (!thread) return;
    const text = composer.trim();
    if (!text) return;
    const device = deviceRef.current;
    const deviceId = device !== "all" ? device : thread.deviceId || devices[0]?.id || "";
    if (!deviceId) {
      message.warning(t("暂无可用设备"));
      return;
    }
    setSending(true);
    try {
      const result = await sendSms({ deviceId, phone: thread.peer, message: text });
      showSmsSendOutcome(result);
      setComposer("");
      scrollToBottomNow();
      window.setTimeout(() => {
        void refreshCurrent(false);
      }, 800);
    } catch (e) {
      message.error(t("发送失败：") + apiMessage(e));
    } finally {
      setSending(false);
    }
  }, [composer, devices, refreshCurrent, scrollToBottomNow, t]);

  const openNewSms = useCallback(() => {
    setNewSmsDevice(deviceRef.current !== "all" ? deviceRef.current : devices[0]?.id || "");
    setNewSmsPhone("");
    setComposer("");
    setNewSmsOpen(true);
  }, [devices]);

  const sendNewSms = useCallback(async () => {
    const phone = newSmsPhone.trim();
    const text = composer.trim();
    const deviceId = newSmsDevice || devices[0]?.id || "";
    if (!deviceId || !phone || !text) {
      message.warning(t("请填写完整信息"));
      return;
    }
    setSending(true);
    try {
      const res = await sendSms({ deviceId, phone, message: text });
      showSmsSendOutcome(res);
      setNewSmsOpen(false);
      setNewSmsPhone("");
      setComposer("");
      window.setTimeout(() => {
        void loadContacts(deviceRef.current, false).then((list) => {
          if (!list) return;
          const matched = list.find((item) => item.peer === phone);
          if (matched) {
            void selectContact(matched.key);
          } else {
            void resolveSelection(deviceRef.current, list, { syncRoute: false, silent: false, scrollToBottom: true });
          }
        });
      }, 800);
    } catch (e) {
      message.error(t("发送失败：") + apiMessage(e));
    } finally {
      setSending(false);
    }
  }, [composer, devices, loadContacts, newSmsDevice, newSmsPhone, resolveSelection, selectContact, t]);

  const deleteMessageAction = useCallback(
    async (m: SMSMessage) => {
      if (!m.id || deletingMessageId === m.id) return;
      const ok = await confirmDialog(t("删除后无法恢复。仅删除短信检测历史记录。"), t("删除这条短信？"), {
        confirmText: t("删除"),
        cancelText: t("取消"),
        type: "warning",
      });
      if (!ok) return;
      setDeletingMessageId(m.id);
      try {
        const res = await deleteMessage(m.id);
        message.success(t("已删除短信"));
        await refreshCurrent(false);
        if (res?.threadEmpty) clearSelection(true);
      } catch (e) {
        message.error(tl("删除失败：") + apiMessage(e));
      } finally {
        setDeletingMessageId(null);
      }
    },
    [deletingMessageId, refreshCurrent, clearSelection, t],
  );

  const deleteThreadAction = useCallback(
    async (t: SmsThread) => {
      if (deletingThreadKey === t.key) return;
      const ok = await confirmDialog(
        lang === "zh"
          ? `将删除与 ${t.peer} 的全部短信历史，无法恢复。仅删除短信检测历史记录。`
          : `Delete ALL message history with ${t.peer}? This cannot be undone. Only the SMS test history is removed.`,
        tl("永久删除整个对话？"),
        { confirmText: tl("删除对话"), cancelText: tl("取消"), type: "warning" },
      );
      if (!ok) return;
      setDeletingThreadKey(t.key);
      try {
        const q: DeleteThreadQuery =
          deviceRef.current !== "all"
						? { deviceId: deviceRef.current, iccid: t.iccid || undefined, imsi: t.iccid ? undefined : t.imsi, peer: t.peer }
						: { deviceId: "all", modemImei: t.modemImei, iccid: t.iccid || undefined, imsi: t.iccid ? undefined : t.imsi, peer: t.peer };
        await deleteThread(q);
        message.success(tl("已删除对话"));
        if (keyRef.current === t.key) clearSelection(true);
        await loadContacts(deviceRef.current, false);
      } catch (e) {
        message.error(tl("删除失败：") + apiMessage(e));
      } finally {
        setDeletingThreadKey(null);
      }
    },
    [deletingThreadKey, clearSelection, loadContacts, lang],
  );

  const closeActionSheet = useCallback(() => {
    setActionSheetOpen(false);
    setActionTarget(null);
  }, []);

  const confirmSheetAction = useCallback(async () => {
    const target = actionTarget;
    closeActionSheet();
    if (!target) return;
    if (target.type === "thread") await deleteThreadAction(target.thread);
    else await deleteMessageAction(target.message);
  }, [actionTarget, closeActionSheet, deleteThreadAction, deleteMessageAction]);

  const onBack = useCallback(() => {
    if (keyRef.current) clearSelection(true);
  }, [clearSelection]);

  useEffect(() => {
    setCanHover(
      typeof window.matchMedia === "function" && window.matchMedia("(hover: hover) and (pointer: fine)").matches,
    );
    const measure = () => {
      const w = pageRef.current?.clientWidth || 0;
      setWidth(w);
      isMobileRef.current = w > 0 && w < MOBILE_BREAKPOINT;
    };
    measure();
    let ro: ResizeObserver | null = null;
    if (typeof ResizeObserver !== "undefined" && pageRef.current) {
      ro = new ResizeObserver(measure);
      ro.observe(pageRef.current);
    } else {
      window.addEventListener("resize", measure);
    }
    return () => {
      ro?.disconnect();
      window.removeEventListener("resize", measure);
    };
  }, []);

  useEffect(() => {
    let cancelled = false;
    (async () => {
      const initialDevice = deviceRef.current;
      const [, contactsList] = await Promise.all([loadDevices(), loadContacts(initialDevice, false)]);
      if (cancelled) return;
      let list = contactsList;
      if (!list && deviceRef.current !== initialDevice) {
        list = await loadContacts(deviceRef.current, false);
        if (cancelled) return;
      }
      await resolveSelection(deviceRef.current, list ?? [], {});
    })();
    return () => {
      cancelled = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => () => clearLongPress(), [clearLongPress]);

  const [mobileFilterOpen, setMobileFilterOpen] = useState(false);
  const activeFilterCount = (selectedCategory !== "all" ? 1 : 0) + (selectedSubscription !== "all" ? 1 : 0);
  const mobileFilterNode = isMobile && (categoryOptions.length > 1 || showSubscriptionBar) ? (
    <Popover isOpen={mobileFilterOpen} onOpenChange={setMobileFilterOpen}>
      <Popover.Trigger
        aria-label={t("筛选")}
        className={cx(
          "relative inline-flex h-9 shrink-0 cursor-pointer items-center justify-center gap-1 rounded-full transition active:scale-95",
          activeFilterCount > 0
            ? "bg-accent/14 px-2.5 text-xs font-medium text-accent dark:bg-accent/22"
            : "w-9 text-muted hover:bg-default/40 hover:text-foreground",
        )}
      >
        <FilterRegular className="h-[17px] w-[17px]" />
        {activeFilterCount > 0 ? (
          <span className="max-w-[58px] truncate">
            {selectedCategory !== "all"
              ? (categoryOptions.find((o) => o.id === selectedCategory)?.label || selectedCategory)
              : activeFilterCount}
          </span>
        ) : null}
      </Popover.Trigger>
      <Popover.Content placement="bottom end" className="z-[3100] w-[min(320px,calc(100vw-1.5rem))] rounded-2xl p-0 shadow-xl">
        <Popover.Dialog className="space-y-3.5 p-3.5 outline-none">
          <div className="flex items-center justify-between">
            <Popover.Heading className="text-sm font-semibold text-foreground">
              {t("筛选")}
            </Popover.Heading>
            {activeFilterCount > 0 ? (
              <button
                type="button"
                onClick={() => {
                  setSelectedCategory("all");
                  selectSubscription("all");
                }}
                className="cursor-pointer text-xs font-medium text-accent hover:opacity-75"
              >
                {t("重置")}
              </button>
            ) : null}
          </div>
          {categoryOptions.length > 1 ? (
            <div className="space-y-2">
              <div className="text-[11px] font-medium text-muted">{t("分类")}</div>
              <div className="flex flex-wrap gap-1.5">
                {categoryOptions.map((opt) => {
                  const active = selectedCategory === opt.id;
                  const style = opt.id !== "all" && opt.id !== "unclassified" ? categoryStyle(opt.id) : null;
                  return (
                    <button
                      key={opt.id}
                      type="button"
                      onClick={() => setSelectedCategory(active && opt.id !== "all" ? "all" : opt.id)}
                      className={cx(
                        "inline-flex cursor-pointer items-center gap-1 rounded-full px-2.5 py-1 text-xs font-medium transition",
                        active
                          ? "bg-accent/14 text-accent dark:bg-accent/22"
                          : "bg-surface-secondary text-foreground/80 hover:bg-default/40",
                      )}
                    >
                      {style ? <span className={cx("size-1.5 shrink-0 rounded-full", style.dot)} /> : null}
                      <span>{opt.label}</span>
                      <span className="font-mono text-[10px] tabular-nums opacity-60">{opt.count}</span>
                    </button>
                  );
                })}
              </div>
            </div>
          ) : null}
          {showSubscriptionBar ? (
            <div className="space-y-2 border-t border-default/40 pt-3">
              <div className="text-[11px] font-medium text-muted">{t("号码")}</div>
              <div className="flex flex-wrap gap-1.5">
                <button
                  type="button"
                  onClick={() => selectSubscription("all")}
                  className={cx(
                    "inline-flex cursor-pointer items-center gap-1 rounded-full px-2.5 py-1 text-xs font-medium transition",
                    selectedSubscription === "all"
                      ? "bg-accent/14 text-accent dark:bg-accent/22"
                      : "bg-surface-secondary text-foreground/80 hover:bg-default/40",
                  )}
                >
                  <span>{t("全部")}</span>
                  <span className="font-mono text-[10px] tabular-nums opacity-60">{contacts.length}</span>
                </button>
                {subscriptionOptions.map((opt) => {
                  const active = selectedSubscription === opt.id;
                  const accent = SUBSCRIPTION_ACCENTS[opt.accentIndex] ?? SUBSCRIPTION_ACCENTS[0];
                  return (
                    <button
                      key={opt.id}
                      type="button"
                      onClick={() => selectSubscription(active ? "all" : opt.id)}
                      className={cx(
                        "inline-flex max-w-full cursor-pointer items-center gap-1 rounded-full px-2.5 py-1 text-xs font-medium transition",
                        active
                          ? "bg-accent/14 text-accent dark:bg-accent/22"
                          : "bg-surface-secondary text-foreground/80 hover:bg-default/40",
                      )}
                    >
                      <span className={cx("size-1.5 shrink-0 rounded-full", opt.known ? accent.dot : "bg-gray-400")} />
                      <span className="truncate font-mono">{opt.label}</span>
                      <span className="font-mono text-[10px] tabular-nums opacity-60">{opt.threadCount}</span>
                    </button>
                  );
                })}
              </div>
            </div>
          ) : null}
        </Popover.Dialog>
      </Popover.Content>
    </Popover>
  ) : null;

  return (
    <div
      ref={pageRef}
      className="sms-page flex min-h-0 flex-1 flex-col overflow-hidden"
    >
      {!(isMobile && (selectedKey || newSmsOpen)) ? (
        <div className="mb-2 flex shrink-0 items-center justify-between gap-2.5 pt-0.5 sm:mb-3 sm:pt-1">
          {isMobile ? (
            <div className="min-w-0 max-w-[calc(100vw-8.5rem)]">
              <Select
                value={selectedDevice}
                onChange={(id) => void selectDevice(id)}
                options={deviceSelectOptions}
                placeholder={t("选择设备")}
                className="!w-auto [&>button]:h-9 [&>button]:min-h-9 [&>button]:w-auto [&>button]:max-w-full [&>button]:rounded-full [&>button]:border-default/50 [&>button]:bg-surface [&>button]:ps-3.5 [&>button]:pe-8 [&>button]:text-xs [&>button]:shadow-xs"
              />
            </div>
          ) : (
            <h1 className="text-xl font-bold tracking-tight text-foreground">{t("信息")}</h1>
          )}
          <div className="flex shrink-0 items-center gap-1.5 sm:gap-2">
            <button
              type="button"
              onClick={() => setExportOpen(true)}
              title={t("导出短信")}
              aria-label={t("导出短信")}
              className="flex size-9 shrink-0 cursor-pointer items-center justify-center rounded-full text-muted transition hover:bg-default/40 hover:text-foreground active:scale-95 sm:size-8 sm:border sm:border-default/60 sm:bg-surface"
            >
              <ArrowDownloadRegular className="h-[18px] w-[18px] sm:text-base" />
            </button>
            {mobileFilterNode}
            <button
              type="button"
              disabled={contactsLoading}
              onClick={refreshAll}
              title={t("刷新")}
              aria-label={t("刷新")}
              className="flex size-9 shrink-0 cursor-pointer items-center justify-center rounded-full text-muted transition hover:bg-default/40 hover:text-foreground active:scale-95 disabled:opacity-50 sm:size-8 sm:border sm:border-default/60 sm:bg-surface"
            >
              <ArrowSyncRegular className={cx("h-[18px] w-[18px] transition-transform duration-500 sm:text-base", contactsLoading && "animate-spin")} />
            </button>
            {!isMobile ? (
              <button
                type="button"
                onClick={openNewSms}
                title={t("新建短信")}
                aria-label={t("新建短信")}
                className="inline-flex h-8 shrink-0 cursor-pointer items-center justify-center gap-1.5 rounded-full bg-accent px-3.5 text-xs font-medium text-accent-foreground shadow-sm transition hover:brightness-105 active:scale-95"
              >
                <ComposeRegular className="text-base" />
                <span>{t("新建短信")}</span>
              </button>
            ) : null}
          </div>
        </div>
      ) : null}
      {devicesError ? (
        <ErrorState
          className="mb-4"
          title={t("设备列表加载失败")}
          message={devicesError.message}
          statusCode={devicesError.status}
          lastSuccessAt={devicesOkAt}
          retryText={t("重试")}
          onRetry={loadDevices}
        />
      ) : null}
      {contactsError ? (
        <ErrorState
          className="mb-6"
          title={t("短信加载失败")}
          message={contactsError.message}
          statusCode={contactsError.status}
          lastSuccessAt={contactsOkAt}
          retryText={t("重试")}
          onRetry={refreshAll}
        />
      ) : null}
      <div className={cx("relative min-h-0 flex-1 overflow-hidden", isDesktop && "ui-card")}>
        {contactsLoading && contacts.length === 0 ? (
          <div className="absolute inset-0 z-20 flex items-center justify-center bg-white/50 backdrop-blur-sm dark:bg-black/20">
            <Spinner className="h-7 w-7 text-[#0ea5e9]" />
          </div>
        ) : null}
        <div className="sms-main-layout">
          {isDesktop ? (
            <div className="flex min-h-0 flex-col border-r border-gray-200/70 dark:border-white/10">
              <div className="flex h-14 shrink-0 items-center justify-between border-b border-gray-200/70 px-4 dark:border-white/10">
                <span className="text-xs font-semibold uppercase tracking-wider text-gray-500 dark:text-gray-400">
                  {t("设备")}
                </span>
                <span className="rounded-md bg-gray-100 px-1.5 py-0.5 font-mono text-[11px] font-medium tabular-nums text-gray-500 dark:bg-white/[0.06] dark:text-gray-400">
                  {devices.length}
                </span>
              </div>
              <div className="min-h-0 flex-1 overflow-auto">
                <div className="flex flex-col gap-1 p-2">
                  {deviceFilters.map((d) => {
                    const active = selectedDevice === d.id;
                    return (
                      <button
                        key={d.id}
                        type="button"
                        onClick={() => void selectDevice(d.id)}
                        className={cx(
                          "flex w-full cursor-pointer items-center justify-between gap-2.5 rounded-lg px-2.5 py-2 text-left transition-colors",
                          active
                            ? "bg-sky-500/12 text-sky-700 ring-1 ring-inset ring-sky-500/25 dark:bg-sky-500/15 dark:text-sky-200 dark:ring-sky-400/25"
                            : "text-gray-700 hover:bg-gray-100/75 dark:text-gray-200 dark:hover:bg-white/[0.05]",
                        )}
                      >
                        <div className="min-w-0 flex-1">
                          <div className="truncate text-[13px] font-medium">{d.label}</div>
                          {d.id !== "all" ? (
                            <div className="truncate text-[11px] text-gray-400 dark:text-gray-500">
                              {d.id}
                            </div>
                          ) : null}
                        </div>
                        {d.id !== "all" ? (
                          <span
                            className={cx(
                              "size-2 shrink-0 rounded-full",
                              d.healthy ? "bg-emerald-500" : "bg-rose-500",
                            )}
                          />
                        ) : null}
                      </button>
                    );
                  })}
                </div>
                {showSubscriptionBar ? (
                  <div className="border-t border-gray-200/70 dark:border-white/10">
                    <div className="px-4 pt-3 pb-1 text-[11px] font-semibold uppercase tracking-wider text-gray-400 dark:text-gray-500">
                      {t("本机号码")}
                    </div>
                    <div role="tablist" aria-label={t("按本机号码筛选")} className="flex flex-col gap-1 p-2">
                      <button
                        type="button"
                        role="tab"
                        aria-selected={selectedSubscription === "all"}
                        onClick={() => selectSubscription("all")}
                        className={cx(
                          "flex w-full cursor-pointer items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left transition-colors",
                          selectedSubscription === "all"
                            ? "bg-sky-500/12 text-sky-700 ring-1 ring-inset ring-sky-500/25 dark:bg-sky-500/15 dark:text-sky-200 dark:ring-sky-400/25"
                            : "text-gray-700 hover:bg-gray-100/75 dark:text-gray-200 dark:hover:bg-white/[0.05]",
                        )}
                      >
                        <span className="truncate text-[13px] font-medium">{t("全部号码")}</span>
                        <span className="shrink-0 font-mono text-[11px] tabular-nums opacity-70">{contacts.length}</span>
                      </button>
                      {subscriptionOptions.map((opt) => {
                        const active = selectedSubscription === opt.id;
                        const accent = SUBSCRIPTION_ACCENTS[opt.accentIndex] ?? SUBSCRIPTION_ACCENTS[0];
                        return (
                          <button
                            key={opt.id}
                            type="button"
                            role="tab"
                            aria-selected={active}
                            onClick={() => selectSubscription(active ? "all" : opt.id)}
                            title={`${opt.label} (${opt.threadCount})`}
                            className={cx(
                              "flex w-full cursor-pointer items-center justify-between gap-2 rounded-lg border px-2.5 py-1.5 text-left transition-colors",
                              active
                                ? accent.pillActive
                                : "border-transparent text-gray-700 hover:bg-gray-100/75 dark:text-gray-200 dark:hover:bg-white/[0.05]",
                            )}
                          >
                            <div className="flex min-w-0 items-center gap-2">
                              <span
                                className={cx("size-2 shrink-0 rounded-full", opt.known ? accent.dot : "bg-gray-400")}
                              />
                              <span className="truncate font-mono text-xs font-medium">{opt.label}</span>
                              {opt.unreadCount > 0 ? (
                                <span className="size-1.5 shrink-0 rounded-full bg-sky-500" />
                              ) : null}
                            </div>
                            <span className="shrink-0 font-mono text-[11px] tabular-nums opacity-70">{opt.threadCount}</span>
                          </button>
                        );
                      })}
                    </div>
                  </div>
                ) : null}
              </div>
            </div>
          ) : null}
          {showContactColumn ? (
            <ContactList
              isMobile={isMobile}
              isDesktop={isDesktop}
              selectedDevice={selectedDevice}
              deviceOptions={deviceSelectOptions}
              onSelectDevice={(id) => void selectDevice(id)}
              selectedSubscription={selectedSubscription}
              subscriptionOptions={subscriptionOptions}
              selectedCategory={selectedCategory}
              categoryOptions={categoryOptions}
              onSelectCategory={setSelectedCategory}
              totalThreadCount={contacts.length}
              iccidPhoneLookup={iccidPhoneLookup}
              onSelectSubscription={selectSubscription}
              searchQuery={searchQuery}
              onSearchChange={setSearch}
              loading={contactsLoading}
              contacts={filteredContacts}
              activeKey={selectedKey}
              isUnread={isUnread}
              deletingKey={deletingThreadKey}
              canHover={canHover}
              onSelect={(key) => {
                setNewSmsOpen(false);
                void selectContact(key);
              }}
              onDelete={(t) => void deleteThreadAction(t)}
              onRowPointerDown={onThreadPointerDown}
              onRowPointerMove={moveLongPress}
              onRowPointerEnd={clearLongPress}
              onNewSms={openNewSms}
            />
          ) : null}
          {showDetailColumn ? (
            <ThreadPanel
              isMobile={isMobile}
              isDesktop={isDesktop}
              selectedDevice={selectedDevice}
              activeThread={activeThread}
              composingNew={newSmsOpen}
              composeDeviceId={newSmsDevice}
              composeDeviceOptions={composeDeviceOptions}
              composePhone={newSmsPhone}
              headerMeta={threadHeaderMeta}
              canLoadMore={!!activeThread && hasMore}
              loadingMore={loadingMore}
              groups={groups}
              deletingMessageId={deletingMessageId}
              canHover={canHover}
              composer={composer}
              composerInfo={composerInfo}
              composerLength={composerLength}
              sending={sending}
              detailRef={detailRef}
              composerRef={composerRef}
              onBack={onBack}
              onCancelCompose={() => setNewSmsOpen(false)}
              onComposeDeviceChange={setNewSmsDevice}
              onComposePhoneChange={setNewSmsPhone}
              onScrollToBottom={scrollToBottomNow}
              onLoadMore={() => void loadMore()}
              onDeleteMessage={(m) => void deleteMessageAction(m)}
              onComposerChange={setComposer}
              onSend={newSmsOpen ? () => void sendNewSms() : () => void sendReply()}
              onDetailScroll={onDetailScroll}
              onMsgPointerDown={onMsgPointerDown}
              onMsgPointerMove={moveLongPress}
              onMsgPointerEnd={clearLongPress}
              categories={categoryNames}
              onChangeCategory={(m, cat) => void handleChangeCategory(m, cat)}
              onInspectClassification={(m) => void handleInspectClassification(m)}
              onCopyCode={(code) => void handleCopyCode(code)}
            />
          ) : null}
        </div>
      </div>
      {actionSheetOpen && isMobile && actionTarget ? (
        <div className="sms-action-sheet-mask animate-[fade-slide-in_0.18s_ease]" onClick={closeActionSheet}>
          <div className="sms-action-sheet" onClick={(e) => e.stopPropagation()}>
            <div className="sms-action-sheet-title">{t("操作")}</div>
            <Button
              variant="danger"
              plain
              block
              icon={<DeleteRegular />}
              onClick={() => void confirmSheetAction()}
            >
              {actionTarget.type === "thread" ? t("删除对话") : t("删除短信")}
            </Button>
            <Button className="!w-full !justify-center" onClick={closeActionSheet}>
              {t("取消")}
            </Button>
          </div>
        </div>
      ) : null}
      {exportOpen && (
        <SmsExportModal devices={devices} defaultDeviceId={selectedDevice} onClose={() => setExportOpen(false)} />
      )}
      {inspectMsg ? (
        <Modal open title={t("短信分类依据")} onClose={() => setInspectMsg(null)}>
          <div className="space-y-3 text-xs">
            <div className="rounded-lg bg-gray-50 p-3 dark:bg-white/[0.05]">
              <div className="font-semibold text-gray-800 dark:text-gray-100">
                当前分类：{inspectMsg.category || "待分类"}（{sourceLabel[inspectMsg.categorySource || ""] || inspectMsg.categorySource || "待分类"}）
              </div>
              <div className="mt-1 whitespace-pre-wrap text-gray-600 dark:text-gray-300">
                {inspectMsg.content || inspectMsg.body}
              </div>
            </div>
            {inspectLoading ? (
              <div className="py-4 text-center text-gray-400">{t("正在加载分类记录…")}</div>
            ) : inspectLogs.length === 0 ? (
              <div className="py-4 text-center text-gray-400">{t("暂无分类调用记录")}</div>
            ) : (
              <div className="max-h-72 space-y-2 overflow-y-auto">
                {inspectLogs.map((log) => (
                  <div key={log.id} className="space-y-1 rounded-lg border border-gray-200/80 p-3 dark:border-white/10">
                    <div className="flex items-center justify-between font-semibold">
                      <span>{log.error ? "调用失败" : log.category || "待分类"} · {sourceLabel[log.source] || log.source}</span>
                      <span className="text-gray-400">{log.latencyMs > 0 ? `${log.latencyMs}ms` : ""}</span>
                    </div>
                    {log.rule ? <div className="text-gray-500">规则：{log.rule}</div> : null}
                    {log.model ? <div className="text-gray-500">模型：{log.model} · 置信度 {Math.round(log.confidence * 100)}%</div> : null}
                    {log.prompt ? <pre className="whitespace-pre-wrap break-all rounded bg-gray-50 p-2 text-[11px] dark:bg-white/[0.04]">发给模型（已脱敏）：{"\n"}{log.prompt}</pre> : null}
                    {log.reply ? <pre className="whitespace-pre-wrap break-all rounded bg-gray-50 p-2 text-[11px] dark:bg-white/[0.04]">模型回复：{"\n"}{log.reply}</pre> : null}
                    {log.error ? <div className="text-rose-500">错误：{log.error}</div> : null}
                  </div>
                ))}
              </div>
            )}
          </div>
        </Modal>
      ) : null}
    </div>
  );
}
