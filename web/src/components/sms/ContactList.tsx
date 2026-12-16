import type { PointerEvent } from "react";
import { ChatMultipleRegular, ChevronRightRegular, DeleteRegular, PersonRegular, SearchRegular } from "@fluentui/react-icons";
import { EmptyState, ListSkeleton, Spinner, type SelectOption } from "../ui";
import { cx } from "../../lib/utils";
import { PeerAvatar } from "../PeerAvatar";
import { peerDisplayTag, phoneRiskBadgeClass } from "../../lib/phonebook";
import {
  SUBSCRIPTION_ACCENTS,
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
    selectedSubscription,
    subscriptionOptions,
    selectedCategory,
    categoryOptions,
    onSelectCategory,
    totalThreadCount,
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

  const showSubscriptionBar = isMobile && shouldShowSubscriptionBar(subscriptionOptions, selectedSubscription);

  return (
    <div className={cx("flex min-h-0 min-w-0 flex-col", isDesktop && "border-r border-gray-200/70 dark:border-white/10")}>
      {/* Search Header aligned to h-14 */}
      <div className="flex h-14 shrink-0 items-center border-b border-gray-200/70 px-3 dark:border-white/10">
        <div className="relative flex w-full items-center">
          <SearchRegular className="pointer-events-none absolute left-3 text-base text-gray-400" />
          <input
            type="search"
            value={searchQuery}
            onChange={(e) => onSearchChange(e.target.value)}
            placeholder={t("搜索联系人/内容/本机号码")}
            className="h-9 w-full rounded-lg border border-gray-200/80 bg-gray-50/70 pl-9 pr-3 text-sm text-gray-900 outline-none transition placeholder:text-gray-400 focus:border-[#0ea5e9] focus:bg-white focus:ring-2 focus:ring-[#0ea5e9]/15 dark:border-white/10 dark:bg-white/[0.05] dark:text-white dark:placeholder:text-gray-500 dark:focus:border-[#38bdf8] dark:focus:bg-white/[0.08]"
          />
        </div>
      </div>
      {(categoryOptions.length > 1 || showSubscriptionBar) ? (
        <div className="flex shrink-0 flex-col gap-2 border-b border-gray-200/70 px-3 py-2 dark:border-white/10">
          {categoryOptions.length > 1 ? (
            <div className="flex max-h-20 flex-wrap items-center gap-1 overflow-y-auto">
              {categoryOptions.map((opt) => {
                const active = selectedCategory === opt.id;
                const style = opt.id !== "all" && opt.id !== "unclassified" ? categoryStyle(opt.id) : null;
                return (
                  <button
                    key={opt.id}
                    type="button"
                    onClick={() => onSelectCategory(active && opt.id !== "all" ? "all" : opt.id)}
                    className={cx(
                      "inline-flex cursor-pointer items-center gap-1 rounded-md border px-2 py-0.5 text-[11px] font-medium transition-colors",
                      active
                        ? "border-sky-500/30 bg-sky-500/12 text-sky-700 dark:border-sky-400/30 dark:bg-sky-500/15 dark:text-sky-300"
                        : "border-gray-200/80 bg-gray-50/70 text-gray-600 hover:bg-gray-100 dark:border-white/10 dark:bg-white/[0.04] dark:text-gray-300 dark:hover:bg-white/[0.08]",
                    )}
                  >
                    {style ? <span className={cx("size-1.5 shrink-0 rounded-full", style.dot)} /> : null}
                    <span>{opt.label}</span>
                    <span className="font-mono text-[10px] tabular-nums opacity-70">{opt.count}</span>
                  </button>
                );
              })}
            </div>
          ) : null}
          {showSubscriptionBar ? (
            <div
              role="tablist"
              aria-label={t("按本机号码筛选")}
              className="flex max-h-24 flex-wrap items-center gap-1 overflow-y-auto"
            >
              <button
                type="button"
                role="tab"
                aria-selected={selectedSubscription === "all"}
                onClick={() => onSelectSubscription("all")}
                className={cx(
                  "inline-flex cursor-pointer items-center gap-1 rounded-md border px-2 py-0.5 text-[11px] font-medium transition-colors",
                  selectedSubscription === "all"
                    ? "border-sky-500/30 bg-sky-500/12 text-sky-700 dark:border-sky-400/30 dark:bg-sky-500/15 dark:text-sky-300"
                    : "border-gray-200/80 bg-gray-50/70 text-gray-600 hover:bg-gray-100 dark:border-white/10 dark:bg-white/[0.04] dark:text-gray-300 dark:hover:bg-white/[0.08]",
                )}
              >
                <span>{t("全部号码")}</span>
                <span className="font-mono text-[10px] tabular-nums opacity-70">{totalThreadCount}</span>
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
                      "inline-flex max-w-full cursor-pointer items-center gap-1 rounded-md border px-2 py-0.5 text-[11px] font-medium transition-colors",
                      active
                        ? accent.pillActive
                        : "border-gray-200/80 bg-gray-50/70 text-gray-600 hover:bg-gray-100 dark:border-white/10 dark:bg-white/[0.04] dark:text-gray-300 dark:hover:bg-white/[0.08]",
                    )}
                  >
                    <span className={cx("size-1.5 shrink-0 rounded-full", opt.known ? accent.dot : "bg-gray-400")} />
                    <span className="truncate font-mono">{opt.label}</span>
                    <span className="font-mono text-[10px] tabular-nums opacity-70">{opt.threadCount}</span>
                    {opt.unreadCount > 0 ? (
                      <span className="size-1.5 shrink-0 rounded-full bg-sky-500" />
                    ) : null}
                  </button>
                );
              })}
            </div>
          ) : null}
        </div>
      ) : null}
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
        <div className="min-h-0 flex-1 overflow-auto p-2">
          <div className="flex flex-col gap-1">
            {contacts.map((thread) => {
              const unread = isUnread(thread);
              const active = activeKey === thread.key;
              const avatarLabel = peerAvatarText(thread.peer);
              const peerTag = peerDisplayTag(thread.peerInfo);
              return (
                <div
                  key={thread.key}
                  className={cx(
                    "sms-thread-row group relative flex items-center gap-2 rounded-lg px-2.5 py-2.5 transition-colors",
                    active
                      ? "bg-sky-500/12 ring-1 ring-inset ring-sky-500/25 dark:bg-sky-500/15 dark:ring-sky-400/25"
                      : "hover:bg-gray-100/75 active:bg-gray-200/60 dark:hover:bg-white/[0.05] dark:active:bg-white/[0.08]",
                  )}
                  onPointerDown={(e) => onRowPointerDown(thread, e)}
                  onPointerMove={onRowPointerMove}
                  onPointerUp={onRowPointerEnd}
                  onPointerCancel={onRowPointerEnd}
                >
                  <button
                    type="button"
                    className="flex min-w-0 flex-1 cursor-pointer items-center gap-2.5 text-left"
                    onClick={() => onSelect(thread.key)}
                  >
                    <span
                      className={cx(
                        "size-1.5 shrink-0 rounded-full transition-opacity",
                        unread ? "bg-sky-500" : "bg-transparent",
                      )}
                    />

                    <PeerAvatar
                      avatarUrl={thread.peerInfo?.avatarUrl}
                      alt={thread.peerInfo?.name || thread.peer}
                      sizeClass="size-10"
                      fallbackClassName="bg-gradient-to-b from-gray-300 to-gray-400 text-xs font-semibold text-white shadow-inner dark:from-white/20 dark:to-white/10"
                      fallback={avatarLabel || <PersonRegular className="text-base" />}
                    />

                    <div
                      className={cx(
                        "min-w-0 flex-1 transition-[padding] duration-150",
                        !isMobile && (canHover ? "group-hover:pr-9 group-focus-within:pr-9" : "pr-9"),
                      )}
                    >
                      <div className="flex items-center justify-between gap-2">
                        <div className="flex min-w-0 flex-1 items-center gap-1.5">
                          <span className="shrink-0 max-w-[62%] truncate text-sm font-semibold tracking-tight text-gray-900 dark:text-white">
                            {thread.peer}
                          </span>
                          {peerTag ? (
                            <span
                              className={cx(
                                "min-w-0 max-w-[84px] truncate rounded-md px-1.5 py-0.5 text-[10px] font-medium leading-none",
                                phoneRiskBadgeClass(thread.peerInfo?.risk),
                              )}
                              title={thread.peerInfo?.verdict || thread.peerInfo?.tag || peerTag}
                            >
                              {peerTag}
                            </span>
                          ) : null}
                          {thread.lastCategory ? (
                            <span
                              className={cx(
                                "min-w-0 shrink-0 truncate rounded-md border px-1.5 py-0.5 text-[10px] font-medium leading-none",
                                categoryStyle(thread.lastCategory).chip,
                              )}
                            >
                              {thread.lastCategory}
                            </span>
                          ) : null}
                        </div>
                        <div className="flex shrink-0 items-center gap-1 text-[11px] text-gray-400 dark:text-gray-500">
                          <span className="tabular-nums">{timeLabel(thread.lastTs)}</span>
                          {isMobile ? <ChevronRightRegular className="text-xs opacity-60" /> : null}
                        </div>
                      </div>
                      <div className="mt-1 line-clamp-2 text-xs leading-relaxed text-gray-500 dark:text-gray-400">
                        {thread.lastMessage}
                      </div>
                    </div>
                  </button>
                  {!isMobile && (
                    <button
                      type="button"
                      disabled={deletingKey === thread.key}
                      aria-label={tl("删除与 ") + thread.peer + tl(" 的对话")}
                      title={tl("删除对话")}
                      onClick={(e) => {
                        e.stopPropagation();
                        onDelete(thread);
                      }}
                      className={cx(
                        "sms-delete-trigger sms-thread-delete-btn inline-flex size-7 shrink-0 cursor-pointer items-center justify-center rounded-md text-gray-400 transition-all duration-150 hover:bg-rose-500/12 hover:text-rose-600 active:scale-95 disabled:cursor-not-allowed disabled:opacity-60 dark:text-gray-500 dark:hover:bg-rose-500/15 dark:hover:text-rose-400",
                        !canHover && "sms-delete-visible",
                      )}
                    >
                      {deletingKey === thread.key ? (
                        <Spinner className="size-3.5 text-current" />
                      ) : (
                        <DeleteRegular className="text-sm" />
                      )}
                    </button>
                  )}
                </div>
              );
            })}
          </div>
        </div>
      )}
    </div>
  );
}
