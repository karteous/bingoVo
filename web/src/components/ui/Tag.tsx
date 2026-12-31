import type { ReactNode } from "react";
import { Chip } from "@heroui/react";
import { cx } from "../../lib/utils";

export type TagType = "success" | "danger" | "warning" | "info" | "primary";

const COLOR_MAP: Record<TagType, "success" | "danger" | "warning" | "default" | "accent"> = {
  success: "success",
  danger: "danger",
  warning: "warning",
  info: "default",
  primary: "accent",
};

/** 兼容全站既有 Tag 接口，底层统一采用 HeroUI v3 Chip。 */
export function Tag({ type = "info", children, className }: { type?: TagType; children: ReactNode; className?: string }) {
  return (
    <Chip
      size="sm"
      variant="soft"
      color={COLOR_MAP[type]}
      className={cx("whitespace-nowrap rounded-md px-2 py-0.5 text-xs font-medium", className)}
    >
      <Chip.Label className="inline-flex items-center gap-1">{children}</Chip.Label>
    </Chip>
  );
}
