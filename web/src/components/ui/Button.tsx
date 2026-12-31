import { forwardRef, type ButtonHTMLAttributes, type MouseEvent, type ReactNode } from "react";
import { Button as HeroButton, Spinner as HeroSpinner } from "@heroui/react";
import { cx } from "../../lib/utils";

export type ButtonVariant = "default" | "primary" | "danger" | "success" | "warning" | "text";
export type ButtonSize = "small" | "default" | "large";

export interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: ButtonVariant;
  size?: ButtonSize;
  loading?: boolean;
  icon?: ReactNode;
  block?: boolean;
  plain?: boolean;
}

const HERO_SIZE: Record<ButtonSize, "sm" | "md" | "lg"> = {
  small: "sm",
  default: "md",
  large: "lg",
};

const TONE_OVERRIDE: Record<string, string> = {
  success: "bg-emerald-600 text-white hover:bg-emerald-500 active:bg-emerald-700",
  "success-plain": "border border-emerald-500/35 bg-emerald-500/10 text-emerald-700 hover:bg-emerald-500/20 dark:text-emerald-300",
  warning: "bg-amber-500 text-white hover:bg-amber-400 active:bg-amber-600",
  "warning-plain": "border border-amber-500/35 bg-amber-500/10 text-amber-700 hover:bg-amber-500/20 dark:text-amber-300",
  "primary-plain": "border border-sky-500/35 bg-sky-500/10 text-sky-700 hover:bg-sky-500/20 dark:text-sky-300",
};

/** 兼容全站既有 Button 接口，底层统一采用 HeroUI v3 Button。 */
export const Button = forwardRef<HTMLButtonElement, ButtonProps>(function Button(
  {
    variant = "default",
    size = "default",
    loading = false,
    icon,
    block = false,
    plain = false,
    className,
    children,
    disabled,
    type = "button",
    onClick,
    title,
    "aria-label": ariaLabel,
    "aria-pressed": ariaPressed,
    "aria-current": ariaCurrent,
    id,
    tabIndex,
    name,
    value,
    form,
  },
  ref,
) {
  const isDisabled = Boolean(disabled || loading);
  let heroVariant: "primary" | "secondary" | "tertiary" | "outline" | "ghost" | "danger" | "danger-soft" = "secondary";
  let extraTone = "";

  if (variant === "primary") {
    heroVariant = plain ? "tertiary" : "primary";
    if (plain) extraTone = TONE_OVERRIDE["primary-plain"];
  } else if (variant === "danger") {
    heroVariant = plain ? "danger-soft" : "danger";
  } else if (variant === "text") {
    heroVariant = "ghost";
  } else if (variant === "success") {
    heroVariant = "secondary";
    extraTone = plain ? TONE_OVERRIDE["success-plain"] : TONE_OVERRIDE.success;
  } else if (variant === "warning") {
    heroVariant = "secondary";
    extraTone = plain ? TONE_OVERRIDE["warning-plain"] : TONE_OVERRIDE.warning;
  } else {
    heroVariant = "secondary";
  }

  return (
    <HeroButton
      ref={ref}
      id={id}
      type={type}
      variant={heroVariant}
      size={HERO_SIZE[size]}
      isPending={loading}
      isDisabled={isDisabled}
      fullWidth={block}
      isIconOnly={!children && Boolean(icon)}
      aria-label={ariaLabel}
      aria-pressed={ariaPressed}
      aria-current={ariaCurrent}
      excludeFromTabOrder={tabIndex !== undefined && tabIndex < 0}
      name={name}
      value={value !== undefined ? String(value) : undefined}
      form={form}
      className={cx(
        "whitespace-nowrap",
        size === "small" && "h-7 min-h-7 px-2.5 text-xs",
        size === "default" && "h-8 min-h-8 px-3.5 text-sm",
        size === "large" && "h-10 min-h-10 px-4 text-sm",
        extraTone,
        className,
      )}
      onPress={(e) => {
        if (onClick) {
          onClick({
            stopPropagation: () => e.continuePropagation?.(),
            preventDefault: () => {},
            currentTarget: e.target as HTMLButtonElement,
            target: e.target as EventTarget,
          } as unknown as MouseEvent<HTMLButtonElement>);
        }
      }}
      {...(title ? { title } : {})}
    >
      {loading ? (
        <HeroSpinner color="current" size="sm" />
      ) : icon ? (
        <span className="inline-flex shrink-0 items-center text-[1.1em]">{icon}</span>
      ) : null}
      {children ? <span className="inline-flex items-center gap-1.5">{children}</span> : null}
    </HeroButton>
  );
});
