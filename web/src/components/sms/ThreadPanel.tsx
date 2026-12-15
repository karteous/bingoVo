import type { KeyboardEvent, PointerEvent, RefObject, UIEvent } from "react";
import { ArrowUpRegular, ChevronLeftRegular, CopyRegular, DeleteRegular, DismissRegular, InfoRegular, PersonRegular } from "@fluentui/react-icons";
import { Button, EmptyState, Select, Spinner, type SelectOption } from "../ui";
import { cx } from "../../lib/utils";
import { PeerAvatar } from "../PeerAvatar";
import { phoneRiskBadgeClass } from "../../lib/phonebook";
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
    <Button
      variant="text"
      size="small"
      loading={loading}
      aria-label={t("删除短信 ") + id}
      title={t("删除短信")}
      onClick={onDelete}
      className={cx("sms-danger-ghost-btn sms-delete-trigger sms-message-delete-btn", !canHover && "sms-delete-visible")}
      icon={<DeleteRegular />}
    />
  );
}

export function ThreadPanel(props: ThreadPanelProps) {
  const { t } = useI18n();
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

  function onComposerKeyDown(e: KeyboardEvent<HTMLTextAreaElement>) {
    if (e.key === "Enter" && !e.shiftKey && !e.ctrlKey && !e.altKey && !e.metaKey) {
      e.preventDefault();
      onSend();
    }
  }

  const avatarText = activeThread ? peerAvatarText(activeThread.peer) : "";
  const canSend =
    composer.trim().length > 0 &&
    !sending &&
    (!composingNew || (composePhone.trim().length > 0 && composeDeviceId.length > 0));
  const showComposer = composingNew || !!activeThread;

  return (
    <div className="flex min-h-0 min-w-0 flex-col">
      {/* iOS Messages Navigation Bar */}
      <div className="flex items-center justify-between gap-3 border-b border-gray-100 px-3.5 py-2.5 dark:border-white/10">
        {composingNew ? (
          <>
            <div className="min-w-0 max-w-[165px]">
              <Select
                value={composeDeviceId}
                onChange={(id) => onComposeDeviceChange?.(id)}
                options={composeDeviceOptions}
                placeholder={t("选择设备")}
                className="!w-auto [&>button]:h-[34px] [&>button]:w-auto [&>button]:max-w-full [&>button]:rounded-full [&>button]:border-transparent [&>button]:bg-gray-200/75 [&>button]:px-3 [&>button]:text-xs dark:[&>button]:bg-white/10 dark:[&>button]:hover:bg-white/15"
              />
            </div>
            <div className="truncate text-[15px] font-semibold text-gray-900 dark:text-white">{t("新信息")}</div>
            <button
              type="button"
              onClick={onCancelCompose}
              title={t("关闭")}
              aria-label={t("关闭")}
              className="flex !h-[34px] !w-[34px] !min-h-0 !min-w-0 shrink-0 items-center justify-center rounded-full bg-gray-200/75 !p-0 text-gray-700 transition hover:bg-gray-300/80 active:scale-95 dark:bg-white/10 dark:text-gray-200 dark:hover:bg-white/15"
            >
              <DismissRegular className="text-base" />
            </button>
          </>
        ) : isMobile && activeThread ? (
          <>
            <button
              type="button"
              onClick={onBack}
              className="flex shrink-0 items-center gap-0.5 rounded-lg py-1 pr-2 text-sm font-medium text-[#007AFF] transition active:opacity-60"
            >
              <ChevronLeftRegular className="text-xl" />
              <span>{t("返回")}</span>
            </button>
            <div className="flex min-w-0 flex-1 flex-col items-center text-center">
              <PeerAvatar
                avatarUrl={activeThread.peerInfo?.avatarUrl}
                alt={activeThread.peerInfo?.name || activeThread.peer}
                sizeClass="h-8 w-8"
                fallbackClassName="bg-gradient-to-b from-gray-300 to-gray-400 text-xs font-semibold text-white dark:from-white/20 dark:to-white/10"
                fallback={avatarText || <PersonRegular className="text-sm" />}
              />
              <div className="mt-1 flex max-w-full items-center justify-center gap-1.5">
                <span className="truncate text-[13px] font-semibold text-gray-900 dark:text-white">
                  {activeThread.peer}
                </span>
                {activeThread.peerInfo?.tag ? (
                  <span
                    className={cx(
                      "max-w-[140px] shrink-0 truncate rounded-full px-1.5 py-0.5 text-[10px] font-medium",
                      phoneRiskBadgeClass(activeThread.peerInfo.risk),
                    )}
                    title={activeThread.peerInfo.verdict || activeThread.peerInfo.tag}
                  >
                    {activeThread.peerInfo.tag}
                  </span>
                ) : null}
              </div>
              <div className="max-w-full truncate text-[10px] text-gray-400">
                {headerMeta.subscription ? headerMeta.subscription.label : fallbackSubtitle}
              </div>
            </div>
            <button
              type="button"
              onClick={onScrollToBottom}
              className="shrink-0 rounded-lg px-2 py-1 text-xs font-medium text-[#007AFF] transition active:opacity-60"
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
                  sizeClass="h-9 w-9"
                  fallbackClassName="bg-gradient-to-b from-gray-300 to-gray-400 text-xs font-semibold text-white dark:from-white/20 dark:to-white/10"
                  fallback={avatarText || <PersonRegular className="text-base" />}
                />
              ) : null}
              <div className="min-w-0">
                <div className="flex min-w-0 items-center gap-2">
                  <span className="truncate text-[15px] font-semibold tracking-tight text-gray-900 dark:text-white">
                    {activeThread?.peer || t("请选择会话")}
                  </span>
                  {activeThread?.peerInfo?.tag ? (
                    <span
                      className={cx(
                        "shrink-0 rounded-full px-2 py-0.5 text-[11px] font-medium",
                        phoneRiskBadgeClass(activeThread.peerInfo.risk),
                      )}
                      title={activeThread.peerInfo.verdict || activeThread.peerInfo.tag}
                    >
                      {activeThread.peerInfo.tag}
                    </span>
                  ) : null}
                </div>
                {activeThread && (headerMeta.subscription || headerMeta.deviceLabel) ? (
                  <div className="mt-0.5 flex flex-wrap items-center gap-2 text-[11px] text-gray-400">
                    {headerMeta.subscription && subAccent ? (
                      <span
                        className={cx(
                          "inline-flex items-center gap-1 rounded-full border px-2 py-0.5 font-mono text-[10px] font-medium",
                          subAccent.badge,
                        )}
                      >
                        <span className={cx("h-1.5 w-1.5 shrink-0 rounded-full", subAccent.dot)} />
                        <span>{tf("本机：{phone}", { phone: headerMeta.subscription.label })}</span>
                      </span>
                    ) : null}
                    {headerMeta.deviceLabel ? (
                      <span>{tf("设备：{device}", { device: headerMeta.deviceLabel })}</span>
                    ) : null}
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
                className="shrink-0 rounded-lg px-2.5 py-1 text-xs font-medium text-[#007AFF] transition hover:bg-[#007AFF]/10 active:opacity-70"
              >
                {t("最新")}
              </button>
            ) : null}
          </>
        )}
      </div>

      {/* iOS New Message Recipient ("收件人：") Row */}
      {composingNew ? (
        <div className="flex items-center gap-2 border-b border-gray-100 px-3.5 py-2.5 dark:border-white/10">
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
          <div className="space-y-4 px-4 py-4 sm:px-5">
            {canLoadMore ? (
              <div className="flex justify-center">
                <Button variant="text" loading={loadingMore} onClick={onLoadMore}>
                  {t("加载更多")}
                </Button>
              </div>
            ) : null}

            {groups.map((g) => (
              <div key={g.date} className="space-y-2.5">
                <div className="flex justify-center py-1">
                  <span className="text-[11px] font-medium text-gray-400 dark:text-gray-500">{g.date}</span>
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
                              "whitespace-pre-wrap break-words px-4 py-2.5 text-[14px] leading-[1.48] shadow-xs",
                              outbound
                                ? "rounded-[20px] rounded-br-[6px] bg-[#007AFF] text-white"
                                : "rounded-[20px] rounded-bl-[6px] bg-[#E9E9EB] text-gray-900 dark:bg-[#262629] dark:text-gray-100",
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
                                  className="inline-flex items-center gap-1 rounded-full border border-cyan-500/30 bg-cyan-500/10 px-2 py-0.5 text-[10px] font-semibold text-cyan-700 transition hover:bg-cyan-500/20 dark:text-cyan-300"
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
                                    "cursor-pointer rounded-full border px-1.5 py-0.5 text-[10px] font-medium outline-none transition",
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
                                    "rounded-full border px-1.5 py-0.5 text-[10px] font-medium",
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
                                  className="inline-flex items-center gap-0.5 rounded px-1 py-0.5 text-[10px] text-gray-400 transition hover:bg-gray-100 hover:text-gray-700 dark:hover:bg-white/10 dark:hover:text-gray-200"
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

      {/* iOS Pill Composer */}
      {showComposer ? (
        <div className="border-t border-gray-100 px-3.5 py-2.5 dark:border-white/10">
          <div className="mb-1.5 flex items-center justify-between px-1 text-[11px] text-gray-400 dark:text-gray-500">
            <span>
              {tf("{encoding} · 预计 {parts} 段 · {length} 字", {
                encoding: composerInfo.encoding,
                parts: composerInfo.parts,
                length: composerLength,
              })}
            </span>
          </div>
          <div className="flex items-end gap-2 rounded-[22px] border border-gray-200/90 bg-white py-1.5 pl-4 pr-1.5 transition focus-within:border-[#007AFF]/50 dark:border-white/15 dark:bg-white/[0.05]">
            <textarea
              ref={composerRef}
              value={composer}
              onChange={(e) => onComposerChange(e.target.value)}
              onKeyDown={onComposerKeyDown}
              placeholder={t("短信")}
              rows={1}
              className="max-h-36 min-h-[28px] flex-1 resize-none bg-transparent py-1 text-[14px] leading-snug text-gray-900 outline-none placeholder:text-gray-400 [field-sizing:content] dark:text-white dark:placeholder:text-gray-500"
            />
            <button
              type="button"
              disabled={!canSend}
              onClick={onSend}
              title={t("发送")}
              aria-label={t("发送")}
              className={cx(
                "flex !h-8 !w-8 !min-h-0 !min-w-0 shrink-0 items-center justify-center rounded-full !p-0 transition active:scale-95",
                canSend
                  ? "bg-[#007AFF] text-white shadow-sm hover:brightness-110"
                  : "bg-gray-200 text-gray-400 dark:bg-white/10 dark:text-gray-500",
              )}
            >
              {sending ? <Spinner className="h-4 w-4 text-current" /> : <ArrowUpRegular className="text-lg" />}
            </button>
          </div>
        </div>
      ) : null}
    </div>
  );
}
