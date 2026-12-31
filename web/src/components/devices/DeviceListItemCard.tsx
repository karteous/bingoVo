import { ChevronRightRegular } from "@fluentui/react-icons";
import type { DeviceListItem } from "../../types";
import { cx } from "../../lib/utils";
import { Tag, StatusDot } from "../ui";
import { deviceStatusMeta } from "./shared";
import { deviceTypeImage } from "../../lib/deviceTypes";

export interface DeviceListItemCardProps {
  device: DeviceListItem;
  selected: boolean;
  statusText: string;
  onSelect: (id: string) => void;
  showDivider?: boolean;
}

export function DeviceListItemCard({ device, selected, statusText, onSelect, showDivider = false }: DeviceListItemCardProps) {
  const meta = deviceStatusMeta(device);
  const localPhone = device.modem?.phoneNumber || device.vowifiRuntime?.localPhone || "";

  return (
    <div className="device-list-item relative">
      {/* 手机端 iOS 缩进细分割线 */}
      {showDivider ? (
        <span className="pointer-events-none absolute top-0 right-0 left-[64px] h-px bg-default/35 md:hidden" />
      ) : null}
      <button
        type="button"
        onClick={() => onSelect(device.id)}
        className={cx(
          "h-full w-full cursor-pointer text-left transition-all",
          // 手机端：iOS 分组列表行，无硬边框
          "px-3.5 py-3 active:bg-default/30",
          // 桌面端：卡片式选中高亮
          "md:rounded-xl md:border md:p-3",
          selected
            ? "md:border-accent/35 md:bg-accent/10"
            : "md:border-default/35 md:hover:bg-default/20",
        )}
      >
        <div className="flex items-center justify-between gap-3">
          <img src={deviceTypeImage(device.deviceType)} alt="" className="h-10 w-10 shrink-0 object-contain" />
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-1.5">
              <span className="truncate text-[15px] font-semibold tracking-tight text-foreground md:text-sm md:font-bold">
                {device.name || device.id}
              </span>
              <StatusDot tone={meta.tone} size="sm" animated={meta.animated} className="md:hidden" />
            </div>
            <div className="mt-0.5 truncate text-xs text-muted tabular-nums">
              {localPhone ? `${localPhone} · ${statusText}` : statusText}
            </div>
            <div className="mt-0.5 hidden truncate text-[11px] text-muted/80 md:block">
              {device.id} · {device.interface || "--"}
            </div>
          </div>
          <div className="flex shrink-0 items-center gap-1.5">
            <StatusDot tone={meta.tone} size="sm" animated={meta.animated} className="hidden md:inline-block" />
            <Tag type={meta.tag}>{meta.label}</Tag>
            <ChevronRightRegular className="h-4 w-4 text-muted/60 md:hidden" />
          </div>
        </div>
      </button>
    </div>
  );
}
