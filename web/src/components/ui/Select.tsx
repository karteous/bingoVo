import type { ReactNode } from "react";
import { Select as HeroSelect, ListBox } from "@heroui/react";
import { cx } from "../../lib/utils";
import { useI18n } from "../../lib/i18n";

export interface SelectOption {
  value: string;
  label: ReactNode;
  disabled?: boolean;
}

export interface SelectProps {
  value?: string;
  onChange?: (value: string) => void;
  options: SelectOption[];
  placeholder?: string;
  disabled?: boolean;
  size?: "default" | "large";
  className?: string;
}

/** 兼容全站既有 Select 接口，底层统一采用 HeroUI v3 Select + ListBox。 */
export function Select({ value, onChange, options, placeholder, disabled, size = "default", className }: SelectProps) {
  const { t } = useI18n();
  const ph = placeholder ?? t("请选择");
  const selected = options.find((opt) => opt.value === value);

  return (
    <HeroSelect
      value={value || null}
      onChange={(next) => {
        if (next !== null && !Array.isArray(next)) onChange?.(String(next));
      }}
      isDisabled={disabled}
      placeholder={ph}
      className={cx("w-full", className)}
      aria-label={ph}
    >
      <HeroSelect.Trigger
        className={cx(
          "w-full items-center rounded-xl border border-default/60 bg-surface ps-3 pe-8 text-sm shadow-xs",
          size === "large" ? "h-10 min-h-10" : "h-9 min-h-9",
        )}
      >
        <HeroSelect.Value className="min-w-0 flex-1 truncate">
          {selected ? selected.label : ph}
        </HeroSelect.Value>
        <HeroSelect.Indicator />
      </HeroSelect.Trigger>
      <HeroSelect.Popover className="z-[3100] max-w-[calc(100vw-1rem)]">
        <ListBox>
          {options.map((option) => (
            <ListBox.Item
              key={option.value}
              id={option.value}
              textValue={typeof option.label === "string" ? option.label : option.value}
              isDisabled={option.disabled}
            >
              <span className="min-w-0 flex-1 truncate">{option.label}</span>
              <ListBox.ItemIndicator />
            </ListBox.Item>
          ))}
        </ListBox>
      </HeroSelect.Popover>
    </HeroSelect>
  );
}
