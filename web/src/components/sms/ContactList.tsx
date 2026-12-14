import type { PointerEvent } from "react";
import { ChatMultipleRegular, ChevronRightRegular, DeleteRegular, PersonRegular, SearchRegular } from "@fluentui/react-icons";
import { Button, EmptyState, ListSkeleton, type SelectOption } from "../ui";
import { cx } from "../../lib/utils";
import {
  SUBSCRIPTION_ACCENTS,
  resolveThreadSubscription,
  shouldShowSubscriptionBar,
  type SubscriptionFilterOption,
} from "./smsSubscription";
import { timeLabel, type SmsThread } from "./smsText";
import { categoryStyle } from "../../lib/smsCategories";
import { tl, useI18n } from "../../lib/i18n";

export interface CategoryFilterOption {
  id: string;
  label: string;
  count: number;
}

export interface ContactListProps {
  isMobile: boolean;
  isDesktop: boolean;
  selectedDevice: string;
  deviceOptions: SelectOption[];
  onSelectDevice: (id: string) => void;
  selectedSubscription: string;
  subscriptionOptions: SubscriptionFilterOption[];
  selectedCategory: string;
  categoryOptions: CategoryFilterOption[];
  onSelectCategory: (cat: string) => void;
  totalThreadCount: number;
  iccidPhoneLookup: ReadonlyMap<string, string>;
  onSelectSubscription: (id: string) => void;
  searchQuery: string;
  onSearchChange: (value: string) => void;
  loading: boolean;
  contacts: SmsThread[];
  activeKey: string;
  isUnread: (t: SmsThread) => boolean;
  deletingKey: string | null;
  canHover: boolean;
  onSelect: (key: string) => void;
  onDelete: (t: SmsThread) => void;
  onRowPointerDown: (t: SmsThread, e: PointerEvent) => void;
  onRowPointerMove: (e: PointerEvent) => void;
  onRowPointerEnd: (e: PointerEvent) => void;
}

function peerAvatarText(peer: string): string {
  const trimmed = (peer || "").trim();
  if (!trimmed) return "";
  const digits = trimmed.replace(/\D/g, "");
  if (digits.length >= 2) return digits.slice(-2);
  const first = Array.from(trimmed)[0];
  return first ? first.toUpperCase() : "";
}

export function ContactList(props: ContactListProps) {
  const { t } = useI18n();
  const {
    isMobile,
    isDesktop,
    selectedDevice,
    deviceOptions,
    onSelectDevice,
    selectedSubscription,
    subscriptionOptions,
    selectedCategory,
    categoryOptions,
    onSelectCategory,
    totalThreadCount,
    iccidPhoneLookup,
    onSelectSubscription,
    searchQuery,
    onSearchChange,
    loading,
    contacts,
    activeKey,
    isUnread,
    deletingKey,
    canHover,
    onSelect,
    onDelete,
    onRowPointerDown,
    onRowPointerMove,
    onRowPointerEnd,
  } = props;

  const showSubscriptionBar = shouldShowSubscriptionBar(subscriptionOptions, selectedSubscription);

  return (
    <div className={cx("flex min-h-0 min-w-0 flex-col", isDesktop && "border-r border-gray-100 dark:border-white/10")}>
      {/* iOS Search Header */}
      <div className="border-b border-gray-100 px-3.5 py-3 dark:border-white/10">
        <div className="relative flex items-center">
          <SearchRegular className="pointer-events-none absolute left-3 text-base text-gray-400" />
          <input
            type="search"
            value={searchQuery}
            onChange={(e) => onSearchChange(e.target.value)}
            placeholder={t("搜索联系人/内容/本机号码")}
            className="h-9 w-full rounded-xl bg-gray-100/90 pl-9 pr-3 text-sm text-gray-900 outline-none transition placeholder:text-gray-400 focus:ring-2 focus:ring-[#007AFF]/30 dark:bg-white/[0.08] dark:text-white dark:placeholder:text-gray-500"
          />
        </div>
        {categoryOptions.length > 1 ? (
          <div className="mt-2 flex max-h-20 flex-wrap items-center gap-1.5 overflow-y-auto pt-0.5">
            {categoryOptions.map((opt) => {
              const active = selectedCategory === opt.id;
              const style = opt.id !== "all" && opt.id !== "unclassified" ? categoryStyle(opt.id) : null;
              return (
                <button
                  key={opt.id}
                  type="button"
                  onClick={() => onSelectCategory(active && opt.id !== "all" ? "all" : opt.id)}
                  className={cx(
                    "inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[11px] font-medium transition-all",
                    active
                      ? "border-[#007AFF]/40 bg-[#007AFF]/12 text-[#007AFF] dark:border-[#0A84FF]/40 dark:bg-[#0A84FF]/20 dark:text-[#64D2FF]"
                      : "border-gray-200/80 bg-gray-50/70 text-gray-600 hover:bg-gray-100/80 dark:border-white/10 dark:bg-white/5 dark:text-gray-300 dark:hover:bg-white/10",
                  )}
                >
                  {style ? <span className={cx("h-1.5 w-1.5 shrink-0 rounded-full", style.dot)} /> : null}
                  <span>{opt.label}</span>
                  <span className="font-mono text-[10px] opacity-70">{opt.count}</span>
                </button>
              );
            })}
          </div>
        ) : null}
        {showSubscriptionBar ? (
          <div
            role="tablist"
            aria-label={t("按本机号码筛选")}
            className="mt-2 flex max-h-24 flex-wrap items-center gap-1.5 overflow-y-auto pt-0.5"
          >
            <button
              type="button"
              role="tab"
              aria-selected={selectedSubscription === "all"}
              onClick={() => onSelectSubscription("all")}
              className={cx(
                "inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-[11px] font-semibold transition-all",
                selectedSubscription === "all"
                  ? "border-indigo-300 bg-indigo-50 text-indigo-700 dark:border-indigo-400/40 dark:bg-indigo-500/15 dark:text-indigo-200"
                  : "border-gray-200/80 bg-gray-50/70 text-gray-600 hover:bg-gray-100/80 dark:border-white/10 dark:bg-white/5 dark:text-gray-300 dark:hover:bg-white/10",
              )}
            >
              <span>{t("全部号码")}</span>
              <span className="font-mono text-[10px] opacity-70">{totalThreadCount}</span>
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
                  onClick={() => onSelectSubscription(active ? "all" : opt.id)}
                  title={`${opt.label} (${opt.threadCount})`}
                  className={cx(
                    "inline-flex max-w-full items-center gap-1.5 rounded-full border px-2.5 py-1 text-[11px] font-medium transition-all",
                    active
                      ? accent.pillActive
                      : "border-gray-200/80 bg-gray-50/70 text-gray-600 hover:bg-gray-100/80 dark:border-white/10 dark:bg-white/5 dark:text-gray-300 dark:hover:bg-white/10",
                  )}
                >
                  <span className={cx("h-1.5 w-1.5 shrink-0 rounded-full", opt.known ? accent.dot : "bg-gray-400")} />
                  <span className="truncate font-mono">{opt.label}</span>
                  <span className="font-mono text-[10px] opacity-70">{opt.threadCount}</span>
                  {opt.unreadCount > 0 ? (
                    <span className="h-1.5 w-1.5 shrink-0 rounded-full bg-indigo-500" />
                  ) : null}
                </button>
              );
            })}
          </div>
        ) : null}
      </div>
      {loading && totalThreadCount === 0 ? (
        <ListSkeleton rows={10} />
      ) : contacts.length === 0 ? (
        <div className="flex flex-1 items-center justify-center p-6">
          <EmptyState
            title={t("暂无会话")}
            subtitle={
              totalThreadCount > 0
                ? t("没有匹配当前筛选条件的会话")
                : t("等待设备收到测试短信，或点击“发送测试短信”")
            }
            icon={<ChatMultipleRegular />}
          />
        </div>
      ) : (
        <div className="min-h-0 flex-1 overflow-auto">
          {contacts.map((thread) => {
            const unread = isUnread(thread);
            const active = activeKey === thread.key;
            const avatarLabel = peerAvatarText(thread.peer);
            const sub = resolveThreadSubscription(thread, iccidPhoneLookup);
            const accent = SUBSCRIPTION_ACCENTS[sub.accentIndex] ?? SUBSCRIPTION_ACCENTS[0];
            const badgeTitle =
              sub.known && thread.lastDeviceName && selectedDevice === "all"
                ? `${thread.lastDeviceName} · ${sub.label}`
                : sub.label || thread.lastDeviceName || "";
            return (
              <div
                key={thread.key}
                className={cx(
                  "sms-thread-item-shell relative",
                  active && "sms-thread-item-shell-active",
                )}
              >
                <div
                  className={cx(
                    "sms-thread-row group flex items-center gap-2.5 px-3 py-2.5 transition-colors",
                    active
                      ? "bg-[#007AFF]/10 dark:bg-[#007AFF]/20"
                      : "hover:bg-gray-50/80 active:bg-gray-100/80 dark:hover:bg-white/[0.04] dark:active:bg-white/[0.07]",
                  )}
                  onPointerDown={(e) => onRowPointerDown(thread, e)}
                  onPointerMove={onRowPointerMove}
                  onPointerUp={onRowPointerEnd}
                  onPointerCancel={onRowPointerEnd}
                >
                  <button
                    type="button"
                    className="flex min-w-0 flex-1 items-center gap-2.5 text-left"
                    onClick={() => onSelect(thread.key)}
                  >
                    {/* iOS Unread Blue Dot */}
                    <span
                      className={cx(
                        "h-2.5 w-2.5 shrink-0 rounded-full transition-opacity",
                        unread ? "bg-[#007AFF]" : "bg-transparent",
                      )}
                    />

                    {/* iOS Contact Avatar */}
                    <div className="flex h-11 w-11 shrink-0 items-center justify-center rounded-full bg-gradient-to-b from-gray-300 to-gray-400 text-sm font-semibold text-white shadow-inner dark:from-white/20 dark:to-white/10">
                      {avatarLabel || <PersonRegular className="text-lg" />}
                    </div>

                    {/* Content */}
                    <div className="min-w-0 flex-1 border-b border-gray-100 pb-2.5 pt-0.5 dark:border-white/[0.07]">
                      <div className="flex items-baseline justify-between gap-2">
                        <div className="flex min-w-0 items-center gap-1.5">
                          <span className="truncate text-[15px] font-semibold tracking-tight text-gray-900 dark:text-white">
                            {thread.peer}
                          </span>
                          {thread.peerInfo?.tag ? (
                            <span
                              className={cx(
                                "max-w-[110px] shrink-0 truncate rounded-full px-1.5 py-0.2 text-[10px] font-medium",
                                thread.peerInfo.risk === "telemarketing" ||
                                  thread.peerInfo.risk === "virtual" ||
                                  thread.peerInfo.risk === "international"
                                  ? "bg-amber-500/12 text-amber-700 dark:text-amber-300"
                                  : "bg-sky-500/12 text-sky-700 dark:text-sky-300",
                              )}
                              title={thread.peerInfo.tag}
                            >
                              {thread.peerInfo.name || thread.peerInfo.tag}
                            </span>
                          ) : null}
                          {thread.lastCategory ? (
                            <span
                              className={cx(
                                "shrink-0 rounded-full border px-1.5 py-0.2 text-[10px] font-medium",
                                categoryStyle(thread.lastCategory).chip,
                              )}
                            >
                              {thread.lastCategory}
                            </span>
                          ) : null}
                        </div>
                        <div className="flex shrink-0 items-center gap-1 text-xs text-gray-400 dark:text-gray-500">
                          <span className="tabular-nums">{timeLabel(thread.lastTs)}</span>
                          <ChevronRightRegular className="text-xs opacity-60" />
                        </div>
                      </div>
                      <div className="mt-0.5 flex items-end justify-between gap-2">
                        <div className="line-clamp-2 min-h-[2.25em] flex-1 text-[13px] leading-[1.35] text-gray-500 dark:text-gray-400">
                          {thread.lastMessage}
                        </div>
                        {sub.known ? (
                          <div
                            title={badgeTitle}
                            className={cx(
                              "inline-flex max-w-[140px] shrink-0 items-center gap-1 rounded-full border px-1.5 py-0.5 font-mono text-[10px] font-medium leading-tight",
                              accent.badge,
                            )}
                          >
                            <span className={cx("h-1.5 w-1.5 shrink-0 rounded-full", accent.dot)} />
                            <span className="truncate">{sub.label}</span>
                          </div>
                        ) : thread.lastDeviceName ? (
                          <span title={badgeTitle} className="shrink-0 rounded-md bg-gray-100 px-1.5 py-0.5 text-[10px] font-medium text-gray-500 dark:bg-white/[0.06] dark:text-gray-400">
                            {thread.lastDeviceName}
                          </span>
                        ) : null}
                      </div>
                    </div>
                  </button>
                  {!isMobile && (
                    <Button
                      variant="text"
                      size="small"
                      loading={deletingKey === thread.key}
                      aria-label={tl("删除与 ") + thread.peer + tl(" 的对话")}
                      title={tl("删除对话")}
                      onClick={(e) => {
                        e.stopPropagation();
                        onDelete(thread);
                      }}
                      className={cx(
                        "sms-danger-ghost-btn sms-delete-trigger sms-thread-delete-btn",
                        !canHover && "sms-delete-visible",
                      )}
                      icon={<DeleteRegular />}
                    />
                  )}
                </div>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
