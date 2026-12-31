import { Switch as HeroSwitch } from "@heroui/react";
import { cx } from "../../lib/utils";

export interface SwitchProps {
  checked: boolean;
  onChange?: (checked: boolean) => void;
  disabled?: boolean;
  loading?: boolean;
  size?: "default" | "small";
  ariaLabel?: string;
}

/** 兼容全站既有 Switch 接口，底层统一采用 HeroUI v3 Switch。 */
export function Switch({ checked, onChange, disabled, loading, size = "default", ariaLabel }: SwitchProps) {
  return (
    <HeroSwitch
      isSelected={checked}
      onChange={onChange}
      isDisabled={Boolean(disabled || loading)}
      size={size === "small" ? "sm" : "md"}
      aria-label={ariaLabel}
      className={cx("inline-flex shrink-0 items-center", loading && "opacity-70")}
    >
      <HeroSwitch.Control>
        <HeroSwitch.Thumb />
      </HeroSwitch.Control>
    </HeroSwitch>
  );
}
