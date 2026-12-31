import { useState } from "react";
import { FilterRegular, SearchRegular } from "@fluentui/react-icons";
import { Popover } from "@heroui/react";
import type { DeviceListItem } from "../../types";
import { Input, Select, Tag, ListSkeleton, EmptyState } from "../ui";
import { cx } from "../../lib/utils";
import { isDeviceOnline, isRegistered, isVoWiFiInUse, lifecycleLabel } from "./shared";
import { DeviceListItemCard } from "./DeviceListItemCard";
import { tl, useI18n } from "../../lib/i18n";

export type StatusFilter = "all" | "online" | "offline";
export type SortKey = "name" | "signal";
export type SortDir = "asc" | "desc";

export interface DeviceListPanelProps {
  loading: boolean;
  query: string;
  statusFilter: StatusFilter;
  sortKey: SortKey;
  sortDir: SortDir;
  selectedId: string;
  filteredDevices: DeviceListItem[];
  deviceCount: number;
  deviceLimit: number;
  onQueryChange: (v: string) => void;
  onStatusFilterChange: (v: StatusFilter) => void;
  onSortKeyChange: (v: SortKey) => void;
  onSortDirChange: (v: SortDir) => void;
  onSelectDevice: (id: string) => void;
}

function primaryLine(d: DeviceListItem): string {
  const phaseLabel = lifecycleLabel(d.lifecyclePhase);
  if (phaseLabel && d.lifecyclePhase !== "online" && d.lifecyclePhase !== "offline") return phaseLabel;
  if (isRegistered(d)) {
    const operator = d.modem?.operator || "--";
    const mode = [d.modem?.networkDuplex, d.modem?.networkMode].filter(Boolean).join(" ") || "--";
    return `${operator} · ${mode}`;
  }
  if (isDeviceOnline(d)) {
    return d.registrationStateLabel === "searching" ? tl("搜索网络中") : d.registrationStateLabel === "denied" ? tl("驻网被拒") : tl("未驻网");
  }
  return tl("控制面恢复中");
}

function statusLine(d: DeviceListItem): string {
  if (isVoWiFiInUse(d)) return "WiFi-Calling";
  return primaryLine(d);
}

export function DeviceListPanel(props: DeviceListPanelProps) {
  const { t } = useI18n();
  const { loading, query, statusFilter, sortKey, sortDir, selectedId, filteredDevices, deviceCount, deviceLimit } = props;
  const [filterOpen, setFilterOpen] = useState(false);
  const hasFilter = statusFilter !== "all" || sortKey !== "name" || sortDir !== "asc";

  return (
    <div className="md:ui-card md:p-5">
      {/* 手机端：苹果风无边框圆角搜索栏 + 筛选 Popover */}
      <div className="mb-3 flex items-center gap-2 md:hidden">
        <div className="relative flex min-w-0 flex-1 items-center">
          <SearchRegular className="pointer-events-none absolute left-3.5 h-4 w-4 text-muted" />
          <input
            type="search"
            value={query}
            onChange={(e) => props.onQueryChange(e.target.value)}
            placeholder={t("搜索")}
            className="h-9 w-full rounded-full bg-surface-secondary/90 pl-9.5 pr-3.5 text-sm text-foreground outline-none transition placeholder:text-muted/70 focus:bg-surface focus:ring-2 focus:ring-inset focus:ring-accent/35 dark:bg-white/[0.08] dark:focus:bg-white/[0.12]"
          />
        </div>
        <Popover isOpen={filterOpen} onOpenChange={setFilterOpen}>
          <Popover.Trigger
            aria-label={t("筛选")}
            className={cx(
              "inline-flex size-9 shrink-0 cursor-pointer items-center justify-center rounded-full transition active:scale-95",
              hasFilter
                ? "bg-accent/14 text-accent dark:bg-accent/22"
                : "bg-surface-secondary/90 text-muted hover:text-foreground dark:bg-white/[0.08]",
            )}
          >
            <FilterRegular className="h-[18px] w-[18px]" />
          </Popover.Trigger>
          <Popover.Content placement="bottom end" className="z-[3100] w-[min(280px,calc(100vw-1.5rem))] rounded-2xl p-0 shadow-xl">
            <Popover.Dialog className="space-y-3.5 p-3.5 outline-none">
              <div className="flex items-center justify-between">
                <Popover.Heading className="text-sm font-semibold text-foreground">{t("筛选与排序")}</Popover.Heading>
                {hasFilter ? (
                  <button
                    type="button"
                    onClick={() => {
                      props.onStatusFilterChange("all");
                      props.onSortKeyChange("name");
                      props.onSortDirChange("asc");
                    }}
                    className="cursor-pointer text-xs font-medium text-accent hover:opacity-75"
                  >
                    {t("重置")}
                  </button>
                ) : null}
              </div>
              <div className="space-y-1.5">
                <div className="text-[11px] font-medium text-muted">{t("状态")}</div>
                <div className="flex flex-wrap gap-1.5">
                  {([
                    { value: "all", label: t("全部") },
                    { value: "online", label: t("在线") },
                    { value: "offline", label: t("离线") },
                  ] as const).map((opt) => (
                    <button
                      key={opt.value}
                      type="button"
                      onClick={() => props.onStatusFilterChange(opt.value)}
                      className={cx(
                        "cursor-pointer rounded-full px-3 py-1 text-xs font-medium transition",
                        statusFilter === opt.value
                          ? "bg-accent/14 text-accent dark:bg-accent/22"
                          : "bg-surface-secondary text-foreground/80",
                      )}
                    >
                      {opt.label}
                    </button>
                  ))}
                </div>
              </div>
              <div className="space-y-1.5 border-t border-default/40 pt-3">
                <div className="text-[11px] font-medium text-muted">{t("排序")}</div>
                <div className="flex flex-wrap gap-1.5">
                  {([
                    { value: "name", label: t("名称") },
                    { value: "signal", label: t("信号") },
                  ] as const).map((opt) => (
                    <button
                      key={opt.value}
                      type="button"
                      onClick={() => props.onSortKeyChange(opt.value)}
                      className={cx(
                        "cursor-pointer rounded-full px-3 py-1 text-xs font-medium transition",
                        sortKey === opt.value
                          ? "bg-accent/14 text-accent dark:bg-accent/22"
                          : "bg-surface-secondary text-foreground/80",
                      )}
                    >
                      {opt.label}
                    </button>
                  ))}
                  <button
                    type="button"
                    onClick={() => props.onSortDirChange(sortDir === "asc" ? "desc" : "asc")}
                    className="cursor-pointer rounded-full bg-surface-secondary px-3 py-1 text-xs font-medium text-foreground/80"
                  >
                    {sortDir === "asc" ? t("升序 ↑") : t("降序 ↓")}
                  </button>
                </div>
              </div>
              {deviceLimit > 0 ? (
                <div className="border-t border-default/40 pt-2.5 text-xs text-muted">
                  {t("配额")}：{deviceCount} / {deviceLimit}
                </div>
              ) : null}
            </Popover.Dialog>
          </Popover.Content>
        </Popover>
      </div>

      {/* 桌面端：保持原有搜索和筛选面板 */}
      <div className="hidden md:block">
        <div className="mb-4 flex items-center gap-3">
          <Input value={query} onChange={(e) => props.onQueryChange(e.target.value)} placeholder={t("搜索设备 / ICCID / IMEI / 网卡")} />
        </div>
        <div className="mb-4 grid grid-cols-2 gap-2">
          <Select
            value={statusFilter}
            onChange={(v) => props.onStatusFilterChange(v as StatusFilter)}
            placeholder={t("在线")}
            options={[
              { value: "all", label: t("全部状态") },
              { value: "online", label: t("仅在线") },
              { value: "offline", label: t("仅离线") },
            ]}
          />
          <Select
            value={sortKey}
            onChange={(v) => props.onSortKeyChange(v as SortKey)}
            placeholder={t("排序")}
            options={[
              { value: "name", label: t("排序：名称") },
              { value: "signal", label: t("排序：信号") },
            ]}
          />
          <Select
            value={sortDir}
            onChange={(v) => props.onSortDirChange(v as SortDir)}
            placeholder={t("方向")}
            options={[
              { value: "asc", label: t("升序") },
              { value: "desc", label: t("降序") },
            ]}
          />
          {deviceLimit > 0 ? (
            <div className="flex items-center">
              <Tag type={deviceCount >= deviceLimit ? "warning" : "info"} className="w-full justify-center">
                {t("配额")} {deviceCount} / {deviceLimit}
              </Tag>
            </div>
          ) : null}
        </div>
      </div>

      {loading && filteredDevices.length === 0 ? (
        <ListSkeleton rows={8} />
      ) : filteredDevices.length === 0 ? (
        <EmptyState title={t("暂无设备")} />
      ) : (
        <div className="device-list-scroll md:max-h-[65vh] md:overflow-y-auto md:pr-1">
          <div className="device-list-grid overflow-hidden rounded-2xl bg-surface/85 md:overflow-visible md:rounded-none md:bg-transparent">
            {filteredDevices.map((d, idx) => (
              <DeviceListItemCard
                key={d.id}
                device={d}
                selected={selectedId === d.id}
                statusText={statusLine(d)}
                onSelect={props.onSelectDevice}
                showDivider={idx > 0}
              />
            ))}
          </div>
        </div>
      )}
    </div>
  );
}
