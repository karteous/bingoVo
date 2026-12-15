import { useState, type ReactNode } from "react";
import { cx } from "../lib/utils";

export function PeerAvatar({
  avatarUrl,
  alt,
  sizeClass = "h-10 w-10",
  className,
  fallbackClassName = "bg-gradient-to-b from-gray-300 to-gray-400 text-white shadow-inner dark:from-white/20 dark:to-white/10",
  fallback,
}: {
  avatarUrl?: string;
  alt?: string;
  sizeClass?: string;
  className?: string;
  fallbackClassName?: string;
  fallback: ReactNode;
}) {
  const [failedUrl, setFailedUrl] = useState<string>("");

  if (avatarUrl && failedUrl !== avatarUrl) {
    return (
      <img
        src={avatarUrl}
        alt={alt || ""}
        loading="lazy"
        onError={() => setFailedUrl(avatarUrl)}
        className={cx(
          sizeClass,
          "shrink-0 rounded-full bg-white object-contain p-1 ring-1 ring-black/10 shadow-xs dark:bg-white/95 dark:ring-white/20",
          className,
        )}
      />
    );
  }

  return (
    <div
      className={cx(
        sizeClass,
        "flex shrink-0 items-center justify-center rounded-full",
        fallbackClassName,
        className,
      )}
    >
      {fallback}
    </div>
  );
}
