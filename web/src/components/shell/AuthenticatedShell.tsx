import { useEffect, useState } from "react";
import { NavLink, Outlet, useLocation, useNavigate } from "react-router-dom";
import {
  BoardRegular,
  CallRegular,
  DocumentTextRegular,
  GlobeRegular,
  HistoryRegular,
  MailRegular,
  NavigationRegular,
  SendClockRegular,
  PanelLeftContractRegular,
  PanelLeftExpandRegular,
  RouterRegular,
  SettingsRegular,
  SignOutRegular,
} from "@fluentui/react-icons";
import { useAuth } from "../../store/auth";
import { useI18n } from "../../lib/i18n";
import { confirmDialog } from "../ui/MessageBox";
import { LanguageSwitch } from "../ui/LanguageSwitch";
import { SwitchDark } from "../ui/SwitchDark";
import { Drawer } from "../ui/Drawer";
import { ErrorBoundary } from "../ui/ErrorBoundary";
import { cx } from "../../lib/utils";
import { BrandLogo } from "./BrandLogo";
import { VersionBadge } from "./VersionBadge";
import { listPlugins, type InstalledPlugin } from "../../extensions";
import { api } from "../../api";
import type { SystemInfo } from "../../types";

const NAV = [
  { to: "/", label: "仪表盘", icon: BoardRegular, end: true },
  { to: "/devices", label: "设备管理", icon: RouterRegular },
  { to: "/proxy", label: "代理管理", icon: GlobeRegular },
  { to: "/sms", label: "短信检测", icon: MailRegular },
  { to: "/phone", label: "电话", icon: CallRegular },
  { to: "/automatic-tasks", label: "自动任务", icon: SendClockRegular },
  { to: "/logs", label: "实时日志", icon: DocumentTextRegular },
  { to: "/settings", label: "系统设置", icon: SettingsRegular },
];

export function AuthenticatedShell({
  isDark,
  onToggleTheme,
}: {
  isDark: boolean;
  onToggleTheme: () => void;
}) {
  const [collapsed, setCollapsed] = useState(false);
  const [isMobile, setIsMobile] = useState(false);
  const [mobileOpen, setMobileOpen] = useState(false);
  const [plugins, setPlugins] = useState<InstalledPlugin[]>([]);
  const [developer, setDeveloper] = useState(false);
  const { logout, user } = useAuth();
  const { t, lang } = useI18n();
  const navigate = useNavigate();
  const location = useLocation();

  useEffect(() => {
    let active = true;
    const load = () => api<SystemInfo>("/system/info").then((info) => {
      if (active) setDeveloper(!!info.developer);
    }).catch(() => {
      if (active) setDeveloper(false);
    });
    void load();
    const timer = window.setInterval(load, 10_000);
    return () => { active = false; window.clearInterval(timer); };
  }, []);

  useEffect(() => {
    const mq = window.matchMedia("(max-width: 767px)");
    const update = () => {
      setIsMobile(mq.matches);
      if (!mq.matches) setMobileOpen(false);
    };
    update();
    window.addEventListener("resize", update, { passive: true });
    return () => window.removeEventListener("resize", update);
  }, []);

  useEffect(() => {
    let active = true;
    const load = () => listPlugins().then((items) => {
      if (active) setPlugins(items || []);
    }).catch(() => undefined);
    void load();
    window.addEventListener("vocat:plugins-changed", load);
    return () => { active = false; window.removeEventListener("vocat:plugins-changed", load); };
  }, []);

  useEffect(() => {
    setMobileOpen(false);
  }, [location.pathname]);

  const isSmsRoute = location.pathname === "/sms" || location.pathname.startsWith("/sms/");
  const isSmsDetail = isSmsRoute && new URLSearchParams(location.search).has("contact");
  const isPhoneRoute = location.pathname === "/phone" || location.pathname.startsWith("/phone/");
  const isFullHeightRoute = isSmsRoute || isPhoneRoute;
  const [smsFullscreen, setSmsFullscreen] = useState(false);

  useEffect(() => {
    const onFullscreen = (e: Event) => {
      setSmsFullscreen(Boolean((e as CustomEvent<boolean>).detail));
    };
    window.addEventListener("vocat:sms-fullscreen", onFullscreen);
    return () => window.removeEventListener("vocat:sms-fullscreen", onFullscreen);
  }, []);

  const hideMobileNav = isMobile && (isSmsDetail || (isSmsRoute && smsFullscreen));

  async function onLogout() {
    const ok = await confirmDialog(t("确认退出登录？"), t("提示"), {
      confirmText: t("退出"),
      cancelText: t("取消"),
      type: "warning",
    });
    if (ok) {
      await logout();
      navigate("/login");
    }
  }

  function toggle() {
    if (isMobile) setMobileOpen(true);
    else setCollapsed((value) => !value);
  }

  function menuList(collapse: boolean) {
    const sidebarPlugins = plugins
      .filter((plugin) => plugin.enabled)
      .flatMap((plugin) => plugin.contributions
        .filter((contribution) => contribution.location === "sidebar")
        .map((contribution) => ({ plugin, contribution })));
    const navItems: Array<(typeof NAV)[number] | { to: string; label: string; icon: typeof GlobeRegular; pluginLabelZH?: string }> = [];
    for (const item of NAV) {
      navItems.push(item);
	  if (developer && item.to === "/proxy") {
		navItems.push({ to: "/export-proxy", label: "导出代理", icon: GlobeRegular });
	  }
	  const itemKey = item.to.replace(/^\//, "") || "dashboard";
      for (const extension of sidebarPlugins.filter((entry) => (entry.contribution.after || "sms") === itemKey)) {
        navItems.push({
          to: `/extensions/${encodeURIComponent(extension.plugin.id)}/${encodeURIComponent(extension.contribution.id)}`,
          label: extension.contribution.label,
          pluginLabelZH: extension.contribution.labelZh,
          icon: GlobeRegular,
        });
      }
    }
    return (
      <nav className={cx("sidebar-menu mt-2", collapse && "is-collapsed")} aria-label={t("主导航")}>
        {navItems.map((item) => {
          const Icon = item.icon;
          const label = "pluginLabelZH" in item && item.pluginLabelZH
            ? (lang === "zh" ? item.pluginLabelZH : item.label)
            : t(item.label);
          return (
            <NavLink
              key={item.to}
              to={item.to}
              end={"end" in item ? item.end : undefined}
              title={collapse ? label : undefined}
              className={({ isActive }) => cx("vocat-menu-item", isActive && "is-active")}
            >
              <span className="vocat-menu-icon">
                <Icon />
              </span>
              <span className="sidebar-menu-label">{label}</span>
            </NavLink>
          );
        })}
      </nav>
    );
  }

  function userCard() {
    return (
      <div className="ui-panel-muted flex items-center gap-3 p-3">
        <div className="flex h-9 w-9 items-center justify-center rounded-xl bg-indigo-50 text-indigo-600 dark:bg-indigo-500/10 dark:text-indigo-300">
          <SettingsRegular className="h-[18px] w-[18px]" />
        </div>
        <div className="min-w-0 flex-1">
          <div className="truncate text-sm font-bold">{user?.username || "Admin"}</div>
          <div className="truncate text-xs text-gray-400">{user?.role || "Administrator"}</div>
        </div>
        <button
          type="button"
          onClick={onLogout}
          aria-label={t("退出登录")}
          className="rounded-lg p-1.5 text-gray-400 transition-colors hover:bg-red-50 hover:text-red-500 dark:hover:bg-red-500/10"
        >
          <SignOutRegular className="h-[18px] w-[18px]" />
        </button>
      </div>
    );
  }

  return (
    <div className="flex h-full min-h-0 overflow-hidden">
      {!isMobile && (
        <aside
          className={cx(
            "ui-glass sidebar-shell relative h-full transition-[width] duration-200",
            collapsed ? "w-[52px]" : "w-[232px]",
          )}
        >
          <div className={cx("flex h-14 items-center px-4", collapsed && "justify-center px-0")}>
            <BrandLogo className="sidebar-brand-logo" />
            {!collapsed && (
              <div className="ml-3">
                <div className="sidebar-brand-title">vocat</div>
                <div className="text-[10px] font-medium leading-tight tracking-wide text-gray-400 dark:text-gray-500">{t("高通模块测试工具")}</div>
              </div>
            )}
          </div>
          {menuList(collapsed)}
          {!collapsed && <div className="absolute bottom-4 w-full px-3">{userCard()}</div>}
        </aside>
      )}

      <Drawer open={isMobile && mobileOpen} onClose={() => setMobileOpen(false)} className="mobile-drawer">
        <div className="sidebar-shell flex h-full flex-col bg-white/95 backdrop-blur-md dark:bg-[#141418]/95">
          <div className="flex h-16 shrink-0 items-center px-4 pt-[env(safe-area-inset-top)]">
            <BrandLogo className="sidebar-brand-logo" />
            <div className="ml-3">
              <div className="sidebar-brand-title">vocat</div>
              <div className="text-[10px] font-medium leading-tight tracking-wide text-gray-400 dark:text-gray-500">{t("高通模块测试工具")}</div>
            </div>
          </div>
          <div className="min-h-0 flex-1 overflow-y-auto pb-2">{menuList(false)}</div>
          <div className="shrink-0 space-y-2.5 border-t border-gray-200/60 px-3 pt-2.5 pb-[max(1rem,env(safe-area-inset-bottom))] dark:border-white/10">
            <div className="flex items-center justify-between px-1">
              <VersionBadge />
              <div className="flex items-center gap-2">
                <LanguageSwitch />
                <SwitchDark isDark={isDark} onToggle={onToggleTheme} />
              </div>
            </div>
            {userCard()}
          </div>
        </div>
      </Drawer>

      <div className="flex h-full min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
        {!isMobile && (
          <header className="ui-glass sticky top-0 z-10 flex h-14 shrink-0 items-center justify-between border-b border-gray-100 px-4 dark:border-white/5 sm:px-5">
            <div className="flex items-center gap-2">
              <button
                type="button"
                onClick={toggle}
                aria-label={collapsed ? t("展开侧栏") : t("收起侧栏")}
                className="rounded-lg px-2 py-1.5 text-gray-500 transition-colors hover:bg-black/5 hover:text-gray-700 dark:text-gray-400 dark:hover:bg-white/10 dark:hover:text-gray-200"
              >
                {!collapsed ? (
                  <PanelLeftContractRegular className="h-5 w-5" />
                ) : (
                  <PanelLeftExpandRegular className="h-5 w-5" />
                )}
              </button>
            </div>
            <div className="flex items-center gap-3">
              <VersionBadge />
              <LanguageSwitch />
              <SwitchDark isDark={isDark} onToggle={onToggleTheme} />
            </div>
          </header>
        )}
        <main
          className={cx(
            "min-h-0 flex-1 bg-gray-50/50 dark:bg-transparent",
            isMobile
              ? hideMobileNav
                ? "px-3 pt-[max(0.5rem,env(safe-area-inset-top))] pb-[max(0.5rem,env(safe-area-inset-bottom))]"
                : "px-3 pt-[max(0.75rem,env(safe-area-inset-top))] pb-[calc(5.25rem+env(safe-area-inset-bottom))]"
              : "p-4 sm:p-6",
            isFullHeightRoute ? "flex flex-col overflow-hidden" : "overflow-auto",
          )}
        >
          <div className={cx("mx-auto w-full", isFullHeightRoute ? "flex min-h-0 flex-1 flex-col" : "main-inner")}>
            <ErrorBoundary title={t("页面渲染失败")}>
              <Outlet />
            </ErrorBoundary>
          </div>
        </main>
        {isMobile && !hideMobileNav && (() => {
          const isHistoryTab =
            location.pathname === "/phone" &&
            new URLSearchParams(location.search).get("tab") === "history";
          const items = [
            { to: "/phone", label: "电话", icon: CallRegular, active: location.pathname === "/phone" && !isHistoryTab },
            { to: "/phone?tab=history", label: "最近", icon: HistoryRegular, active: isHistoryTab },
            { to: "/sms", label: "短信", icon: MailRegular, active: location.pathname === "/sms" || location.pathname.startsWith("/sms/") },
            { to: "/devices", label: "设备", icon: RouterRegular, active: location.pathname === "/devices" || location.pathname.startsWith("/devices/") },
          ];
          return (
            <div className="pointer-events-none fixed inset-x-0 bottom-0 z-40 px-4 pb-[max(0.75rem,env(safe-area-inset-bottom))]">
              <nav
                aria-label={t("底部导航")}
                className="pointer-events-auto mx-auto grid w-full max-w-[400px] grid-cols-5 items-center gap-1 rounded-full border border-white/70 bg-surface/80 p-1.5 shadow-[0_12px_32px_rgba(15,23,42,0.12),0_2px_8px_rgba(15,23,42,0.06)] backdrop-blur-2xl dark:border-white/12 dark:bg-surface/75 dark:shadow-[0_12px_36px_rgba(0,0,0,0.5)]"
              >
                {items.map((item) => {
                  const Icon = item.icon;
                  return (
                    <NavLink
                      key={item.to}
                      to={item.to}
                      className={cx(
                        "flex min-h-[48px] flex-col items-center justify-center gap-0.5 rounded-full px-1 py-1 text-[11px] transition-all duration-200 active:scale-95",
                        item.active
                          ? "bg-accent/14 font-semibold text-accent shadow-xs dark:bg-accent/20"
                          : "font-medium text-muted hover:bg-default/35 hover:text-foreground",
                      )}
                    >
                      <Icon className="h-[20px] w-[20px]" />
                      <span className="truncate leading-none">{t(item.label)}</span>
                    </NavLink>
                  );
                })}
                <button
                  type="button"
                  onClick={() => setMobileOpen(true)}
                  aria-label={t("打开侧边栏")}
                  className="flex min-h-[48px] flex-col items-center justify-center gap-0.5 rounded-full px-1 py-1 text-[11px] font-medium text-muted transition-all duration-200 hover:bg-default/35 hover:text-foreground active:scale-95"
                >
                  <NavigationRegular className="h-[20px] w-[20px]" />
                  <span className="truncate leading-none">{t("菜单")}</span>
                </button>
              </nav>
            </div>
          );
        })()}
      </div>
    </div>
  );
}
