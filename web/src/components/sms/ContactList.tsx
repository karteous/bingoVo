import type { PointerEvent } from "react";
import { ChatMultipleRegular, ChevronRightRegular, ComposeRegular, DeleteRegular, PersonRegular, SearchRegular } from "@fluentui/react-icons";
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
  onNewSms?: () => void;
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
    onNewSms,
  } = props;

  const showSubscriptionBar = isMobile && shouldShowSubscriptionBar(subscriptionOptions, selectedSubscription);

  return (
    <div className={cx("flex min-h-0 min-w-0 flex-col", isDesktop && "border-r border-gray-200/70 dark:border-white/10")}>
      {/* 搜索栏（iOS 圆角胶囊无边框风） */}
      <div className={cx("flex shrink-0 items-center gap-2", isDesktop ? "h-14 border-b border-default/40 px-3" : "pb-2 pt-0.5")}>
        <div className="relative flex min-w-0 flex-1 items-center">
          <SearchRegular className="pointer-events-none absolute left-3.5 h-4 w-4 text-muted" />
          <input
            type="search"
            value={searchQuery}
            onChange={(e) => onSearchChange(e.target.value)}
            placeholder={t("搜索")}
            className="h-9 w-full rounded-full bg-surface-secondary/90 pl-9.5 pr-3.5 text-sm text-foreground outline-none transition placeholder:text-muted/70 focus:bg-surface focus:ring-2 focus:ring-inset focus:ring-accent/35 dark:bg-white/[0.08] dark:focus:bg-white/[0.12]"
          />
        </div>
        {isMobile && onNewSms ? (
          <button
            type="button"
            onClick={onNewSms}
            title={t("新建短信")}
            aria-label={t("新建短信")}
            className="inline-flex size-9 shrink-0 cursor-pointer items-center justify-center rounded-full bg-accent text-accent-foreground shadow-sm transition hover:brightness-105 active:scale-95"
          >
            <ComposeRegular className="h-[18px] w-[18px]" />
          </button>
        ) : null}
      </div>
      {isDesktop && categoryOptions.length > 1 ? (
        <div className="flex shrink-0 flex-col gap-1.5 border-b border-default/40 px-3 py-2">
          <div className="no-scrollbar flex flex-wrap items-center gap-1 max-h-20 overflow-y-auto">
            {categoryOptions.map((opt) => {
              const active = selectedCategory === opt.id;
              const style = opt.id !== "all" && opt.id !== "unclassified" ? categoryStyle(opt.id) : null;
              return (
                <button
                  key={opt.id}
                  type="button"
                  onClick={() => onSelectCategory(active && opt.id !== "all" ? "all" : opt.id)}
                  className={cx(
                    "inline-flex shrink-0 cursor-pointer items-center gap-1 whitespace-nowrap rounded-full px-2.5 py-1 text-[11px] font-medium transition-colors",
                    active
                      ? "bg-accent/14 text-accent dark:bg-accent/22"
                      : "bg-surface-secondary/80 text-muted hover:bg-default/40 hover:text-foreground dark:bg-white/[0.06]",
                  )}
                >
                  {style ? <span className={cx("size-1.5 shrink-0 rounded-full", style.dot)} /> : null}
                  <span>{opt.label}</span>
                  <span className="font-mono text-[10px] tabular-nums opacity-65">{opt.count}</span>
                </button>
              );
            })}
          </div>
        </div>
      ) : null}
      {loading && totalThreadCount === 0 ? (
        <ListSkeleton rows={10} />
      ) : contacts.length === 0 ? (
        <div className="flex flex-1 items-center justify-center p-6">
          <EmptyState
            title={t("暂无会话")}
            subtitle={totalThreadCount > 0 ? t("无匹配结果") : undefined}
            icon={<ChatMultipleRegular />}
          />
        </div>
      ) : (
        <div className={cx("min-h-0 flex-1 overflow-auto", isDesktop ? "p-2" : "px-0")}>
          <div className="flex flex-col">
            {contacts.map((thread, idx) => {
              const unread = isUnread(thread);
              const active = activeKey === thread.key;
              const avatarLabel = peerAvatarText(thread.peer);
              const peerTag = peerDisplayTag(thread.peerInfo);
              return (
                <div
                  key={thread.key}
                  className={cx(
                    "sms-thread-row group relative flex items-center gap-2 transition-colors",
                    isDesktop
                      ? "rounded-xl px-2.5 py-2.5 mb-0.5"
                      : "px-1 py-3 active:bg-default/30",
                    active && isDesktop
                      ? "bg-accent/12 dark:bg-accent/18"
                      : isDesktop
                        ? "hover:bg-default/30"
                        : "",
                  )}
                  onPointerDown={(e) => onRowPointerDown(thread, e)}
                  onPointerMove={onRowPointerMove}
                  onPointerUp={onRowPointerEnd}
                  onPointerCancel={onRowPointerEnd}
                >
                  {/* iOS 缩进细分割线（从文字左侧开始） */}
                  {!isDesktop && idx > 0 ? (
                    <span className="pointer-events-none absolute top-0 right-0 left-[56px] h-px bg-default/40" />
                  ) : null}
                  <button
                    type="button"
                    className="flex min-w-0 flex-1 cursor-pointer items-center gap-3 text-left"
                    onClick={() => onSelect(thread.key)}
                  >
                    <PeerAvatar
                      avatarUrl={thread.peerInfo?.avatarUrl}
                      alt={thread.peerInfo?.name || thread.peer}
                      sizeClass={isDesktop ? "size-10" : "size-11"}
                      fallbackClassName="bg-gradient-to-b from-slate-300 to-slate-400 text-xs font-semibold text-white dark:from-white/20 dark:to-white/10"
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
                          <span className={cx("max-w-[62%] shrink-0 truncate text-[15px] tracking-tight text-foreground sm:text-sm", unread ? "font-bold" : "font-semibold")}>
                            {thread.peer}
                          </span>
                          {peerTag ? (
                            <span
                              className={cx(
                                "min-w-0 max-w-[84px] truncate rounded-full px-1.5 py-0.5 text-[10px] font-medium leading-none",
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
                                "min-w-0 shrink-0 truncate rounded-full px-1.5 py-0.5 text-[10px] font-medium leading-none",
                                categoryStyle(thread.lastCategory).chip,
                                "border-0",
                              )}
                            >
                              {thread.lastCategory}
                            </span>
                          ) : null}
                        </div>
                        <div className="flex shrink-0 items-center gap-0.5 text-[12px] text-muted">
                          <span className="tabular-nums">{timeLabel(thread.lastTs)}</span>
                          {isMobile ? <ChevronRightRegular className="h-3.5 w-3.5 opacity-45" /> : null}
                        </div>
                      </div>
                      <div className={cx("mt-0.5 line-clamp-2 text-[13px] leading-snug sm:text-xs", unread ? "text-foreground/80" : "text-muted")}>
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
