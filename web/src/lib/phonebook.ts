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
