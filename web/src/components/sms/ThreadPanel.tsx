import type { KeyboardEvent, PointerEvent, RefObject, UIEvent } from "react";
import { ArrowUpRegular, CheckmarkRegular, ChevronDownRegular, ChevronLeftRegular, CopyRegular, DeleteRegular, DismissRegular, InfoRegular, PersonRegular } from "@fluentui/react-icons";
import { Dropdown, Label } from "@heroui/react";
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

function renderBodyWithCopyableCode(
  body: string,
  code: string | undefined,
  outbound: boolean,
  onCopyCode?: (code: string) => void,
) {
  if (outbound || !body || !code || !onCopyCode) return body;
  const idx = body.indexOf(code);
  if (idx === -1) return body;
  return (
    <>
      {body.slice(0, idx)}
      <button
        type="button"
        onPointerDown={(e) => e.stopPropagation()}
        onClick={(e) => {
          e.stopPropagation();
          onCopyCode(code);
        }}
        title="点击复制验证码"
        className="inline cursor-pointer font-semibold text-accent underline decoration-accent/65 underline-offset-2 transition hover:opacity-75 active:opacity-50"
      >
        {code}
      </button>
      {body.slice(idx + code.length)}
    </>
  );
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
          "flex shrink-0 items-center justify-between gap-2 border-b border-default/40",
          isDesktop ? "h-14 px-4" : "min-h-12 px-0 pb-2 pt-0.5",
        )}
      >
        {composingNew ? (
          <>
            <div className="min-w-0 max-w-[56vw]">
              <Select
                value={composeDeviceId}
                onChange={(id) => onComposeDeviceChange?.(id)}
                options={composeDeviceOptions}
                placeholder={t("选择设备")}
                className="!w-auto [&>button]:h-8 [&>button]:min-h-8 [&>button]:w-auto [&>button]:max-w-full [&>button]:rounded-full [&>button]:border-default/50 [&>button]:bg-surface [&>button]:ps-3 [&>button]:pe-8 [&>button]:text-xs [&>button]:shadow-xs"
              />
            </div>
            <div className="truncate text-sm font-semibold text-foreground">{t("新信息")}</div>
            <button
              type="button"
              onClick={onCancelCompose}
              title={t("关闭")}
              aria-label={t("关闭")}
              className="flex size-8 shrink-0 cursor-pointer items-center justify-center rounded-full text-muted transition hover:bg-default/40 hover:text-foreground active:scale-95"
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
            <div className="flex min-w-0 flex-1 items-center justify-center gap-2">
              <PeerAvatar
                avatarUrl={activeThread.peerInfo?.avatarUrl}
                alt={activeThread.peerInfo?.name || activeThread.peer}
                sizeClass="size-8"
                fallbackClassName="bg-gradient-to-b from-slate-300 to-slate-400 text-xs font-semibold text-white dark:from-white/20 dark:to-white/10"
                fallback={avatarText || <PersonRegular className="text-sm" />}
              />
              <div className="min-w-0 text-left">
                <div className="flex items-center gap-1.5">
                  <span className="truncate text-sm font-semibold leading-tight text-foreground">
                    {activeThread.peer}
                  </span>
                  {activePeerTag ? (
                    <span
                      className={cx(
                        "max-w-[100px] shrink-0 truncate rounded-full px-1.5 py-0.5 text-[10px] font-medium leading-none",
                        phoneRiskBadgeClass(activeThread.peerInfo?.risk),
                      )}
                      title={activeThread.peerInfo?.verdict || activeThread.peerInfo?.tag || activePeerTag}
                    >
                      {activePeerTag}
                    </span>
                  ) : null}
                </div>
                <div className="truncate text-[10px] leading-tight text-muted">
                  {combinedLineLabel || fallbackSubtitle}
                </div>
              </div>
            </div>
            <div className="w-12 shrink-0" aria-hidden="true" />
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
        <div className="flex-1" />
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
                <div className="flex justify-center py-0.5">
                  <span className="text-[11px] font-medium text-muted">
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
                              "whitespace-pre-wrap break-words px-3.5 py-2 text-[15px] leading-[1.45] sm:text-[14px]",
                              outbound
                                ? "rounded-[20px] rounded-br-[6px] bg-accent text-accent-foreground"
                                : "rounded-[20px] rounded-bl-[6px] bg-surface-secondary text-foreground dark:bg-white/[0.1]",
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
                            {messageBody(m) ? (
                              renderBodyWithCopyableCode(messageBody(m), m.verificationCode, outbound, onCopyCode)
                            ) : (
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
                          {!outbound && m.sender && m.sender !== activeThread.peer ? (
                            <span className="font-medium text-gray-500 dark:text-gray-400">{m.sender}</span>
                          ) : null}
                          {isDesktop && hasDevice ? (
                            <span className="rounded bg-gray-100 px-1.5 py-0.5 text-[10px] font-medium text-gray-500 dark:bg-white/[0.06] dark:text-gray-400">
                              {m.deviceName}
                            </span>
                          ) : null}
                          <span className="tabular-nums">
                            {new Date(m.timestamp).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })}
                          </span>
                          {!outbound ? (
                            <>
                              {m.verificationCode && onCopyCode && !messageBody(m).includes(m.verificationCode) ? (
                                <button
                                  type="button"
                                  onPointerDown={(e) => e.stopPropagation()}
                                  onClick={(e) => {
                                    e.stopPropagation();
                                    onCopyCode(m.verificationCode!);
                                  }}
                                  className="inline-flex cursor-pointer items-center gap-1 rounded-full bg-accent/12 px-2 py-0.5 text-[10px] font-semibold text-accent transition hover:bg-accent/20 active:scale-95"
                                >
                                  <CopyRegular className="text-[11px]" />
                                  <span>{m.verificationCode}</span>
                                </button>
                              ) : null}
                              {onChangeCategory && categories.length > 0 ? (
                                <Dropdown>
                                  <Dropdown.Trigger
                                    aria-label={t("修改分类")}
                                    onPointerDown={(e) => e.stopPropagation()}
                                    onClick={(e) => e.stopPropagation()}
                                    className={cx(
                                      "inline-flex cursor-pointer items-center gap-1 rounded-full border-0 px-2 py-0.5 text-[10px] font-medium leading-tight outline-none transition hover:brightness-95 active:scale-95",
                                      categoryStyle(m.category || "").chip,
                                    )}
                                  >
                                    <span className={cx("size-1.5 shrink-0 rounded-full", categoryStyle(m.category || "").dot)} />
                                    <span>{m.category || t("待分类")}</span>
                                    <ChevronDownRegular className="size-2.5 shrink-0 opacity-65" />
                                  </Dropdown.Trigger>
                                  <Dropdown.Popover placement="bottom start" className="z-[3100] min-w-[144px]">
                                    <Dropdown.Menu
                                      aria-label={t("选择分类")}
                                      onAction={(key) => {
                                        const cat = String(key);
                                        if (cat && cat !== m.category) onChangeCategory(m, cat);
                                      }}
                                    >
                                      {categories.map((cat) => {
                                        const catStyle = categoryStyle(cat);
                                        const active = m.category === cat;
                                        return (
                                          <Dropdown.Item key={cat} id={cat} textValue={cat}>
                                            <span className={cx("size-2 shrink-0 rounded-full", catStyle.dot)} />
                                            <Label className={cx("flex-1 text-xs", active && "font-semibold text-accent")}>
                                              {cat}
                                            </Label>
                                            {active ? <CheckmarkRegular className="size-3.5 shrink-0 text-accent" /> : null}
                                          </Dropdown.Item>
                                        );
                                      })}
                                    </Dropdown.Menu>
                                  </Dropdown.Popover>
                                </Dropdown>
                              ) : m.category ? (
                                <span
                                  className={cx(
                                    "inline-flex items-center gap-1 rounded-full border-0 px-2 py-0.5 text-[10px] font-medium",
                                    categoryStyle(m.category).chip,
                                  )}
                                >
                                  <span className={cx("size-1.5 shrink-0 rounded-full", categoryStyle(m.category).dot)} />
                                  <span>{m.category}</span>
                                </span>
                              ) : null}
                              {onInspectClassification ? (
                                <button
                                  type="button"
                                  onPointerDown={(e) => e.stopPropagation()}
                                  onClick={(e) => {
                                    e.stopPropagation();
                                    onInspectClassification(m);
                                  }}
                                  title={t("分类依据")}
                                  aria-label={t("分类依据")}
                                  className="inline-flex cursor-pointer items-center justify-center rounded-full p-1 text-muted transition hover:bg-default/35 hover:text-foreground"
                                >
                                  <InfoRegular className="h-3.5 w-3.5" />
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
          <EmptyState title={t("请选择一个会话")} />
        </div>
      )}

      {/* iMessage 圆角胶囊输入栏 */}
      {showComposer ? (
        <div className={cx("shrink-0", isDesktop ? "border-t border-default/40 p-3" : "pt-2 pb-0.5")}>
          <div className="flex w-full min-w-0 items-end gap-2 overflow-hidden rounded-[24px] bg-surface-secondary/90 py-1.5 pl-4 pr-1.5 transition focus-within:bg-surface focus-within:ring-2 focus-within:ring-inset focus-within:ring-accent/35 dark:bg-white/[0.08] dark:focus-within:bg-white/[0.12]">
            <textarea
              ref={composerRef}
              value={composer}
              onChange={(e) => onComposerChange(e.target.value)}
              onKeyDown={onComposerKeyDown}
              onFocus={() => {
                window.setTimeout(() => onScrollToBottom(), 180);
              }}
              placeholder={t("短信")}
              rows={1}
              className="max-h-32 min-h-[28px] min-w-0 flex-1 resize-none bg-transparent py-1 text-[16px] leading-snug text-foreground outline-none placeholder:text-muted/70 [field-sizing:content] sm:text-sm"
            />
            <button
              type="button"
              disabled={!canSend}
              onClick={onSend}
              title={t("发送")}
              aria-label={t("发送")}
              className={cx(
                "flex size-8 shrink-0 items-center justify-center rounded-full transition active:scale-95",
                canSend
                  ? "cursor-pointer bg-accent text-accent-foreground hover:brightness-105"
                  : "cursor-not-allowed bg-default/50 text-muted/60",
              )}
            >
              {sending ? <Spinner className="size-4 text-current" /> : <ArrowUpRegular className="h-4 w-4" />}
            </button>
          </div>
          {composerLength > 0 ? (
            <div className="mt-1 px-3 text-right text-[10px] tabular-nums text-muted">
              {tf("{encoding} · 预计 {parts} 段 · {length} 字", {
                encoding: composerInfo.encoding,
                parts: composerInfo.parts,
                length: composerLength,
              })}
            </div>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}
