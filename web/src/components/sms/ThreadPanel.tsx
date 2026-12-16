import type { KeyboardEvent, PointerEvent, RefObject, UIEvent } from "react";
import { ArrowUpRegular, ChevronLeftRegular, CopyRegular, DeleteRegular, DismissRegular, InfoRegular, PersonRegular } from "@fluentui/react-icons";
import { Button, EmptyState, Select, Spinner, type SelectOption } from "../ui";
import { cx } from "../../lib/utils";
import { PeerAvatar } from "../PeerAvatar";
import { peerDisplayTag, phoneRiskBadgeClass } from "../../lib/phonebook";
import { categoryStyle } from "../../lib/smsCategories";
import type { SMSMessage } from "../../types";
import {
  messageBody,
  messageDeliveryIndicator,
  messageType,
  type MessageGroup,
  type SmsEncodingInfo,
  type SmsThread,
} from "./smsText";
import { SUBSCRIPTION_ACCENTS, type ThreadHeaderMeta } from "./smsSubscription";
import { tf, useI18n } from "../../lib/i18n";

export interface ThreadPanelProps {
  isMobile: boolean;
  isDesktop: boolean;
  selectedDevice: string;
  activeThread: SmsThread | null;
  composingNew?: boolean;
  composeDeviceId?: string;
  composeDeviceOptions?: SelectOption[];
  composePhone?: string;
  headerMeta: ThreadHeaderMeta;
  canLoadMore: boolean;
  loadingMore: boolean;
  groups: MessageGroup[];
  deletingMessageId: number | null;
  canHover: boolean;
  composer: string;
  composerInfo: SmsEncodingInfo;
  composerLength: number;
  sending: boolean;
  detailRef: RefObject<HTMLDivElement | null>;
  composerRef: RefObject<HTMLTextAreaElement | null>;
  onBack: () => void;
  onCancelCompose?: () => void;
  onComposeDeviceChange?: (id: string) => void;
  onComposePhoneChange?: (phone: string) => void;
  onScrollToBottom: () => void;
  onLoadMore: () => void;
  onDeleteMessage: (m: SMSMessage) => void;
  onComposerChange: (v: string) => void;
  onSend: () => void;
  onDetailScroll: (e: UIEvent<HTMLDivElement>) => void;
  onMsgPointerDown: (m: SMSMessage, e: PointerEvent) => void;
  onMsgPointerMove: (e: PointerEvent) => void;
  onMsgPointerEnd: (e: PointerEvent) => void;
  categories?: string[];
  onChangeCategory?: (m: SMSMessage, category: string) => void;
  onInspectClassification?: (m: SMSMessage) => void;
  onCopyCode?: (code: string) => void;
}

function peerAvatarText(peer: string): string {
  const trimmed = (peer || "").trim();
  if (!trimmed) return "";
  const digits = trimmed.replace(/\D/g, "");
  if (digits.length >= 2) return digits.slice(-2);
  const first = Array.from(trimmed)[0];
  return first ? first.toUpperCase() : "";
}

function DeleteMsgButton({
  loading,
  id,
  canHover,
  onDelete,
}: {
  loading: boolean;
  id: number;
  canHover: boolean;
  onDelete: () => void;
}) {
  const { t } = useI18n();
  return (
    <button
      type="button"
      disabled={loading}
      aria-label={t("删除短信 ") + id}
      title={t("删除短信")}
      onClick={onDelete}
      className={cx(
        "sms-delete-trigger sms-message-delete-btn inline-flex size-7 shrink-0 cursor-pointer items-center justify-center rounded-md text-gray-400 transition-all duration-150 hover:bg-rose-500/12 hover:text-rose-600 active:scale-95 disabled:cursor-not-allowed disabled:opacity-60 dark:text-gray-500 dark:hover:bg-rose-500/15 dark:hover:text-rose-400",
        !canHover && "sms-delete-visible",
      )}
    >
      {loading ? <Spinner className="size-3.5 text-current" /> : <DeleteRegular className="text-sm" />}
    </button>
  );
}

export function ThreadPanel(props: ThreadPanelProps) {
  const { t, lang } = useI18n();
  const {
    isMobile,
    isDesktop,
    selectedDevice,
    activeThread,
    composingNew = false,
    composeDeviceId = "",
    composeDeviceOptions = [],
    composePhone = "",
    headerMeta,
    canLoadMore,
    loadingMore,
    groups,
    deletingMessageId,
    canHover,
    composer,
    composerInfo,
    composerLength,
    sending,
    detailRef,
    composerRef,
    onBack,
    onCancelCompose,
    onComposeDeviceChange,
    onComposePhoneChange,
    onScrollToBottom,
    onLoadMore,
    onDeleteMessage,
    onComposerChange,
    onSend,
    onDetailScroll,
    onMsgPointerDown,
    onMsgPointerMove,
    onMsgPointerEnd,
    categories = [],
    onChangeCategory,
    onInspectClassification,
    onCopyCode,
  } = props;

  const subAccent = headerMeta.subscription
    ? SUBSCRIPTION_ACCENTS[headerMeta.subscription.accentIndex] ?? SUBSCRIPTION_ACCENTS[0]
    : null;
  const fallbackSubtitle =
    selectedDevice === "all"
      ? t("全部设备")
      : tf("设备：{device}", { device: headerMeta.deviceLabel || selectedDevice });
  const colon = lang === "zh" ? "：" : ": ";
  const combinedLineLabel =
    headerMeta.deviceLabel && headerMeta.subscription
      ? `${headerMeta.deviceLabel}${colon}${headerMeta.subscription.label}`
      : headerMeta.subscription?.label || headerMeta.deviceLabel || "";

  function onComposerKeyDown(e: KeyboardEvent<HTMLTextAreaElement>) {
    if (e.key === "Enter" && !e.shiftKey && !e.ctrlKey && !e.altKey && !e.metaKey) {
      e.preventDefault();
      onSend();
    }
  }

  const avatarText = activeThread ? peerAvatarText(activeThread.peer) : "";
  const activePeerTag = peerDisplayTag(activeThread?.peerInfo);
  const canSend =
    composer.trim().length > 0 &&
    !sending &&
    (!composingNew || (composePhone.trim().length > 0 && composeDeviceId.length > 0));
  const showComposer = composingNew || !!activeThread;

  return (
    <div className="flex min-h-0 min-w-0 flex-col">
      {/* Thread Header aligned to h-14 on desktop */}
      <div
        className={cx(
          "flex shrink-0 items-center justify-between gap-3 border-b border-gray-200/70 px-4 dark:border-white/10",
          isDesktop ? "h-14" : "min-h-14 py-2",
        )}
      >
        {composingNew ? (
          <>
            <div className="min-w-0 max-w-[165px]">
              <Select
                value={composeDeviceId}
                onChange={(id) => onComposeDeviceChange?.(id)}
                options={composeDeviceOptions}
                placeholder={t("选择设备")}
                className="!w-auto [&>button]:h-8 [&>button]:w-auto [&>button]:max-w-full [&>button]:rounded-lg [&>button]:border-gray-200/80 [&>button]:bg-gray-50/70 [&>button]:px-3 [&>button]:text-xs dark:[&>button]:border-white/10 dark:[&>button]:bg-white/5 dark:[&>button]:hover:bg-white/10"
              />
            </div>
            <div className="truncate text-sm font-semibold text-gray-900 dark:text-white">{t("新信息")}</div>
            <button
              type="button"
              onClick={onCancelCompose}
              title={t("关闭")}
              aria-label={t("关闭")}
              className="flex size-8 shrink-0 cursor-pointer items-center justify-center rounded-lg border border-gray-200/80 bg-white/80 text-gray-600 transition hover:bg-gray-100 active:scale-95 dark:border-white/10 dark:bg-white/5 dark:text-gray-300 dark:hover:bg-white/10"
            >
              <DismissRegular className="text-base" />
            </button>
          </>
        ) : isMobile && activeThread ? (
          <>
            <button
              type="button"
              onClick={onBack}
              className="flex shrink-0 cursor-pointer items-center gap-0.5 rounded-lg py-1 pr-2 text-sm font-medium text-[#0ea5e9] transition active:opacity-60"
            >
              <ChevronLeftRegular className="text-xl" />
              <span>{t("返回")}</span>
            </button>
            <div className="flex min-w-0 flex-1 flex-col items-center text-center">
              <PeerAvatar
                avatarUrl={activeThread.peerInfo?.avatarUrl}
                alt={activeThread.peerInfo?.name || activeThread.peer}
                sizeClass="size-8"
                fallbackClassName="bg-gradient-to-b from-gray-300 to-gray-400 text-xs font-semibold text-white dark:from-white/20 dark:to-white/10"
                fallback={avatarText || <PersonRegular className="text-sm" />}
              />
              <div className="mt-1 flex max-w-full items-center justify-center gap-1.5">
                <span className="truncate text-[13px] font-semibold text-gray-900 dark:text-white">
                  {activeThread.peer}
                </span>
                {activePeerTag ? (
                  <span
                    className={cx(
                      "max-w-[140px] shrink-0 truncate rounded-md px-1.5 py-0.5 text-[10px] font-medium",
                      phoneRiskBadgeClass(activeThread.peerInfo?.risk),
                    )}
                    title={activeThread.peerInfo?.verdict || activeThread.peerInfo?.tag || activePeerTag}
                  >
                    {activePeerTag}
                  </span>
                ) : null}
              </div>
              <div className="max-w-full truncate text-[10px] text-gray-400">
                {combinedLineLabel || fallbackSubtitle}
              </div>
            </div>
            <button
              type="button"
              onClick={onScrollToBottom}
              className="shrink-0 cursor-pointer rounded-md px-2 py-1 text-xs font-medium text-[#0ea5e9] transition active:opacity-60"
            >
              {t("最新")}
            </button>
          </>
        ) : (
          <>
            <div className="flex min-w-0 items-center gap-3">
              {activeThread ? (
                <PeerAvatar
                  avatarUrl={activeThread.peerInfo?.avatarUrl}
                  alt={activeThread.peerInfo?.name || activeThread.peer}
                  sizeClass="size-9"
                  fallbackClassName="bg-gradient-to-b from-gray-300 to-gray-400 text-xs font-semibold text-white dark:from-white/20 dark:to-white/10"
                  fallback={avatarText || <PersonRegular className="text-base" />}
                />
              ) : null}
              <div className="min-w-0">
                <div className="flex min-w-0 items-center gap-2">
                  <span className="truncate text-sm font-semibold tracking-tight text-gray-900 dark:text-white">
                    {activeThread?.peer || t("请选择会话")}
                  </span>
                  {activePeerTag ? (
                    <span
                      className={cx(
                        "shrink-0 rounded-md px-1.5 py-0.5 text-[10px] font-medium leading-none",
                        phoneRiskBadgeClass(activeThread?.peerInfo?.risk),
                      )}
                      title={activeThread?.peerInfo?.verdict || activeThread?.peerInfo?.tag || activePeerTag}
                    >
                      {activePeerTag}
                    </span>
                  ) : null}
                </div>
                {activeThread && combinedLineLabel ? (
                  <div className="mt-0.5 flex items-center text-[11px] text-gray-400">
                    {headerMeta.subscription && subAccent ? (
                      <span
                        className={cx(
                          "inline-flex max-w-full items-center gap-1.5 rounded-md border px-1.5 py-0.5 text-[10px] font-medium leading-none",
                          subAccent.badge,
                        )}
                      >
                        <span className={cx("size-1.5 shrink-0 rounded-full", subAccent.dot)} />
                        <span className="truncate">
                          {headerMeta.deviceLabel ? (
                            <>
                              <span>
                                {headerMeta.deviceLabel}
                                {colon}
                              </span>
                              <span className="font-mono">{headerMeta.subscription.label}</span>
                            </>
                          ) : (
                            <span className="font-mono">{headerMeta.subscription.label}</span>
                          )}
                        </span>
                      </span>
                    ) : (
                      <span className="truncate">{combinedLineLabel}</span>
                    )}
                  </div>
                ) : (
                  <div className="truncate text-[11px] text-gray-400">{fallbackSubtitle}</div>
                )}
              </div>
            </div>
            {activeThread ? (
              <button
                type="button"
                onClick={onScrollToBottom}
                className="shrink-0 cursor-pointer rounded-md px-2.5 py-1 text-xs font-medium text-[#0ea5e9] transition hover:bg-sky-500/10 active:opacity-70"
              >
                {t("最新")}
              </button>
            ) : null}
          </>
        )}
      </div>

      {/* New Message Recipient ("收件人：") Row */}
      {composingNew ? (
        <div className="flex items-center gap-2 border-b border-gray-200/70 px-4 py-2.5 dark:border-white/10">
          <span className="shrink-0 text-sm text-gray-400 dark:text-gray-500">{t("收件人：")}</span>
          <input
            type="tel"
            autoFocus
            value={composePhone}
            onChange={(e) => onComposePhoneChange?.(e.target.value)}
            placeholder="+12025550177"
            className="min-w-0 flex-1 bg-transparent text-sm text-gray-900 outline-none placeholder:text-gray-300 dark:text-white dark:placeholder:text-gray-600"
          />
        </div>
      ) : null}

      {/* Messages Body */}
      {composingNew ? (
        <div className="flex flex-1 items-center justify-center p-6 text-center text-xs text-gray-400 dark:text-gray-500">
          {t("输入收件人号码并在下方发送短信")}
        </div>
      ) : activeThread ? (
        <div ref={detailRef} onScroll={onDetailScroll} className="sms-detail-scroll min-h-0 flex-1 overflow-y-auto">
          <div className="flex flex-col gap-4 px-4 py-4 sm:px-5">
            {canLoadMore ? (
              <div className="flex justify-center">
                <Button variant="text" loading={loadingMore} onClick={onLoadMore}>
                  {t("加载更多")}
                </Button>
              </div>
            ) : null}

            {groups.map((g) => (
              <div key={g.date} className="flex flex-col gap-2.5">
                <div className="flex justify-center py-1">
                  <span className="rounded-full bg-gray-100/90 px-2.5 py-0.5 text-[11px] font-medium text-gray-500 dark:bg-white/[0.06] dark:text-gray-400">
                    {g.date}
                  </span>
                </div>
                {g.items.map((m) => {
                  const outbound = messageType(m) !== 1;
                  const delivery = messageDeliveryIndicator(m);
                  const hasDevice = !!m.deviceName;
                  return (
                    <div key={m.id} className={cx("flex", outbound ? "justify-end" : "justify-start")}>
                      <div
                        className={cx("sms-msg-wrapper group flex max-w-[82%] flex-col sm:max-w-[74%]", outbound ? "items-end" : "items-start")}
                        onPointerDown={(e) => onMsgPointerDown(m, e)}
                        onPointerMove={onMsgPointerMove}
                        onPointerUp={onMsgPointerEnd}
                        onPointerCancel={onMsgPointerEnd}
                      >
                        <div className={cx("flex items-end gap-1.5", outbound && "flex-row-reverse")}>
                          <div
                            className={cx(
                              // pre-wrap keeps the line breaks senders type; normal white-space would fold them into spaces.
                              "whitespace-pre-wrap break-words px-3.5 py-2.5 text-[14px] leading-[1.5] shadow-xs",
                              outbound
                                ? "rounded-2xl rounded-br-sm bg-[#0ea5e9] text-white"
                                : "rounded-2xl rounded-bl-sm bg-gray-100 text-gray-900 dark:bg-white/[0.08] dark:text-gray-100",
                            )}
                          >
                            {m.decodeError ? (
                              <div
                                className={cx(
                                  "mb-1 text-xs",
                                  outbound ? "text-amber-200" : "text-amber-700 dark:text-amber-400",
                                )}
                                role="status"
                              >
                                {t("短信解析失败")}：{m.decodeError}
                              </div>
                            ) : null}
                            {messageBody(m) || (
                              <span className={outbound ? "text-white/70" : "text-gray-400"}>{t("短信正文为空")}</span>
                            )}
                          </div>
                          {isDesktop ? (
                            <DeleteMsgButton
                              loading={deletingMessageId === m.id}
                              id={m.id}
                              canHover={canHover}
                              onDelete={() => onDeleteMessage(m)}
                            />
                          ) : null}
                        </div>

                        <div
                          className={cx(
                            "mt-1 flex flex-wrap items-center gap-1.5 px-1 text-[10px] text-gray-400 dark:text-gray-500",
                            outbound ? "justify-end" : "justify-start",
                          )}
                        >
                          {!outbound && m.sender ? (
                            <span className="font-medium text-gray-500 dark:text-gray-400">{m.sender}</span>
                          ) : null}
                          {hasDevice ? (
                            <span className="rounded bg-gray-100 px-1.5 py-0.5 text-[10px] font-medium text-gray-500 dark:bg-white/[0.06] dark:text-gray-400">
                              {m.deviceName}
                            </span>
                          ) : null}
                          <span className="tabular-nums">
                            {new Date(m.timestamp).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })}
                          </span>
                          {!outbound ? (
                            <>
                              {m.verificationCode && onCopyCode ? (
                                <button
                                  type="button"
                                  onClick={() => onCopyCode(m.verificationCode!)}
                                  className="inline-flex cursor-pointer items-center gap-1 rounded-md border border-cyan-500/30 bg-cyan-500/10 px-1.5 py-0.5 text-[10px] font-semibold text-cyan-700 transition hover:bg-cyan-500/20 dark:text-cyan-300"
                                >
                                  <CopyRegular className="text-[11px]" />
                                  <span>{m.verificationCode}</span>
                                </button>
                              ) : null}
                              {onChangeCategory && categories.length > 0 ? (
                                <select
                                  value={m.category || ""}
                                  aria-label={t("修改分类")}
                                  onChange={(e) => {
                                    if (e.target.value) onChangeCategory(m, e.target.value);
                                  }}
                                  className={cx(
                                    "cursor-pointer rounded-md border px-1.5 py-0.5 text-[10px] font-medium outline-none transition",
                                    categoryStyle(m.category || "").chip,
                                  )}
                                >
                                  <option value="" disabled>
                                    {t("待分类")}
                                  </option>
                                  {categories.map((cat) => (
                                    <option key={cat} value={cat}>
                                      {cat}
                                    </option>
                                  ))}
                                </select>
                              ) : m.category ? (
                                <span
                                  className={cx(
                                    "rounded-md border px-1.5 py-0.5 text-[10px] font-medium",
                                    categoryStyle(m.category).chip,
                                  )}
                                >
                                  {m.category}
                                </span>
                              ) : null}
                              {onInspectClassification ? (
                                <button
                                  type="button"
                                  onClick={() => onInspectClassification(m)}
                                  title={t("分类依据")}
                                  className="inline-flex cursor-pointer items-center gap-0.5 rounded-md px-1.5 py-0.5 text-[10px] text-gray-400 transition hover:bg-gray-100 hover:text-gray-700 dark:hover:bg-white/10 dark:hover:text-gray-200"
                                >
                                  <InfoRegular className="text-[11px]" />
                                  <span>{t("依据")}</span>
                                </button>
                              ) : null}
                            </>
                          ) : null}
                          {outbound && delivery === "delivered" ? (
                            <span className="font-medium text-emerald-500" title="已确认送达">
                              ✓✓
                            </span>
                          ) : outbound && delivery === "accepted_unconfirmed" ? (
                            <span className="font-medium text-amber-500" title="已提交，尚未确认送达">
                              ✓
                            </span>
                          ) : outbound && delivery === "failed" ? (
                            <span className="font-medium text-[#FF3B30]" title="发送失败">
                              ✗
                            </span>
                          ) : outbound ? (
                            <span className="font-medium text-gray-400" title="发送状态未知">
                              ?
                            </span>
                          ) : null}
                        </div>
                      </div>
                    </div>
                  );
                })}
              </div>
            ))}
            <div className="h-1" />
          </div>
        </div>
      ) : (
        <div className="flex flex-1 items-center justify-center p-6">
          <EmptyState title={t("请选择一个会话")} subtitle={t("从左侧联系人列表进入短信明细")} />
        </div>
      )}

      {/* shadcn Card-in-Card Composer */}
      {showComposer ? (
        <div className="shrink-0 border-t border-gray-200/70 p-3 dark:border-white/10">
          <div className="rounded-xl border border-gray-200/90 bg-gray-50/60 p-2.5 transition focus-within:border-[#0ea5e9]/60 focus-within:bg-white focus-within:ring-2 focus-within:ring-[#0ea5e9]/15 dark:border-white/10 dark:bg-white/[0.04] dark:focus-within:border-[#38bdf8]/60 dark:focus-within:bg-white/[0.06]">
            <textarea
              ref={composerRef}
              value={composer}
              onChange={(e) => onComposerChange(e.target.value)}
              onKeyDown={onComposerKeyDown}
              placeholder={t("短信")}
              rows={1}
              className="max-h-36 min-h-[32px] w-full resize-none bg-transparent text-sm leading-relaxed text-gray-900 outline-none placeholder:text-gray-400 [field-sizing:content] dark:text-white dark:placeholder:text-gray-500"
            />
            <div className="mt-2 flex items-center justify-between gap-2 border-t border-gray-200/60 pt-2 dark:border-white/[0.06]">
              <span className="text-[11px] tabular-nums text-gray-400 dark:text-gray-500">
                {tf("{encoding} · 预计 {parts} 段 · {length} 字", {
                  encoding: composerInfo.encoding,
                  parts: composerInfo.parts,
                  length: composerLength,
                })}
              </span>
              <button
                type="button"
                disabled={!canSend}
                onClick={onSend}
                title={t("发送")}
                aria-label={t("发送")}
                className={cx(
                  "flex size-8 shrink-0 items-center justify-center rounded-lg transition active:scale-95",
                  canSend
                    ? "cursor-pointer bg-[#0ea5e9] text-white shadow-xs hover:bg-[#38bdf8]"
                    : "cursor-not-allowed bg-gray-200 text-gray-400 dark:bg-white/10 dark:text-gray-500",
                )}
              >
                {sending ? <Spinner className="size-4 text-current" /> : <ArrowUpRegular className="text-base" />}
              </button>
            </div>
          </div>
        </div>
      ) : null}
    </div>
  );
}
