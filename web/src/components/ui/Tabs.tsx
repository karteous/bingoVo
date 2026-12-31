import type { ReactNode } from "react";
import { Tabs as HeroTabs } from "@heroui/react";
import { cx } from "../../lib/utils";

export interface TabItem {
  key: string;
  label: ReactNode;
  disabled?: boolean;
}

/** 兼容全站既有 Tabs 接口，底层统一采用 HeroUI v3 Tabs。 */
export function Tabs({
  tabs,
  value,
  onChange,
  className,
}: {
  tabs: TabItem[];
  value: string;
  onChange: (key: string) => void;
  className?: string;
}) {
  return (
    <HeroTabs
      selectedKey={value}
      onSelectionChange={(key) => onChange(String(key))}
      variant="secondary"
      className={cx("w-full", className)}
    >
      <HeroTabs.ListContainer>
        <HeroTabs.List aria-label="Tabs" className="w-fit max-w-full">
          {tabs.map((tab) => (
            <HeroTabs.Tab
              key={tab.key}
              id={tab.key}
              isDisabled={tab.disabled}
              className="whitespace-nowrap px-3.5 py-2 text-sm font-medium"
            >
              {tab.label}
              <HeroTabs.Indicator />
            </HeroTabs.Tab>
          ))}
        </HeroTabs.List>
      </HeroTabs.ListContainer>
    </HeroTabs>
  );
}
