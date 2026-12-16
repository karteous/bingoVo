import type { PhoneLookupInfo } from "../types";

export function hasNotablePeer(info?: PhoneLookupInfo): boolean {
  if (!info) return false;
  return Boolean(info.name || (info.risk && info.risk !== "service"));
}

export function peerLocationText(info?: PhoneLookupInfo): string {
  if (!info) return "";
  if (info.region) return info.region;
  const parts = [info.province, info.city].filter(Boolean);
  return Array.from(new Set(parts)).join(" ");
}

export function peerDisplayTag(info?: PhoneLookupInfo): string {
  if (!info) return "";
  if (info.name) return info.name;
  if (info.label) return info.label;
  if (info.risk && info.risk !== "service" && info.risk !== "virtual" && info.tag) {
    return info.tag;
  }
  return peerLocationText(info);
}

export function phoneRiskBadgeClass(risk?: string): string {
  switch (risk) {
    case "harass":
    case "telemarketing":
      return "bg-rose-500/12 text-rose-700 dark:text-rose-300";
    case "courier":
      return "bg-emerald-500/12 text-emerald-700 dark:text-emerald-300";
    case "virtual":
    case "international":
      return "bg-amber-500/12 text-amber-700 dark:text-amber-300";
    default:
      return "bg-sky-500/12 text-sky-700 dark:text-sky-300";
  }
}
