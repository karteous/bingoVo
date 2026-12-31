import { ArrowSyncRegular, PowerRegular, ChatRegular } from "@fluentui/react-icons";
import { Button, Spinner, Switch } from "../ui";
import type { DeviceDetail } from "./types";
import { useI18n } from "../../lib/i18n";
import { deviceTypeImage } from "../../lib/deviceTypes";
import { isVoWiFiInUse } from "./shared";

export interface DeviceDetailHeaderProps {
  device: DeviceDetail;
	dataToggling: boolean;
	dataToggleTarget: boolean | null;
	modemRebooting: boolean;
  rebooting: boolean;
  reconnectingVoWiFi: boolean;
  onCopyText: (text: string) => void;
	onToggleRoamingData: (enabled: boolean) => void;
  onReconnectVowifi: () => void;
  onRebootModem: () => void;
  onOpenSms: () => void;
	wifiCallingOnly?: boolean;
	modemControlOnly?: boolean;
}

export function DeviceDetailHeader(props: DeviceDetailHeaderProps) {
  const { t } = useI18n();
  const { device } = props;
	const vowifiInUse = isVoWiFiInUse(device);
  return (
    <div className="rounded-2xl bg-surface/85 p-4 md:ui-card md:p-6">
      <div className="flex flex-col gap-3.5 lg:flex-row lg:items-center lg:justify-between">
        <div className="min-w-0">
          <div className="flex items-center gap-3">
            <img src={deviceTypeImage(device.deviceType)} alt="" className="h-11 w-11 flex-shrink-0 object-contain" />
            <div className="min-w-0">
              <div className="truncate text-lg font-bold tracking-tight text-foreground sm:text-xl">{device.name || device.id}</div>
              <div className="mt-0.5 truncate text-xs text-muted">
                <span className="cursor-pointer font-mono hover:underline" onClick={() => props.onCopyText(device.id)}>
                  {device.id}
                </span>
              </div>
            </div>
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2">
		  {vowifiInUse ? (
            <Button loading={props.reconnectingVoWiFi} onClick={props.onReconnectVowifi} className="rounded-full" icon={<ArrowSyncRegular />}>
              {t("重连 VoWiFi")}
            </Button>
		  ) : device.developerEnabled && !props.wifiCallingOnly ? (
			<div
			  className="flex h-8 items-center gap-2 rounded-full bg-surface-secondary px-3 text-sm text-foreground"
			  title={t("蜂窝数据仅进入 Export Proxy 的受保护路由，不会成为主机默认出口")}
			>
			  <span>{t("漫游数据")}</span>
			  <Switch
				checked={!!device.networkEnabled}
				loading={props.dataToggling}
				disabled={props.dataToggling || !device.interface}
				onChange={props.onToggleRoamingData}
				size="small"
				ariaLabel={t("漫游数据")}
			  />
			  {props.modemRebooting ? (
				<span className="inline-flex items-center gap-1 whitespace-nowrap text-xs text-muted" aria-live="polite">
				  <Spinner className="h-3.5 w-3.5" />
				  {t("模组重启中...")}
				</span>
			  ) : props.dataToggling && props.dataToggleTarget !== null ? (
				<span className="inline-flex items-center gap-1 whitespace-nowrap text-xs text-muted" aria-live="polite">
				  <Spinner className="h-3.5 w-3.5" />
				  {props.dataToggleTarget ? t("正在开启...") : t("正在关闭...")}
				</span>
			  ) : null}
			</div>
		  ) : null}
		  {!props.wifiCallingOnly && !props.modemControlOnly ? <Button loading={props.rebooting} onClick={props.onRebootModem} variant="danger" plain className="rounded-full" icon={<PowerRegular />}>
            {t("重启模组")}
		  </Button> : null}
          {!props.modemControlOnly ? <Button onClick={props.onOpenSms} className="rounded-full" icon={<ChatRegular />}>
            {t("短信")}
          </Button> : null}
        </div>
      </div>
    </div>
  );
}
