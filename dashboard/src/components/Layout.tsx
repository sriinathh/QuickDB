import React, { useState } from "react";
import {
  Activity,
  BookOpen,
  ChevronLeft,
  ChevronRight,
  Database,
  History,
  LayoutDashboard,
  Link2,
  LogOut,
  Menu,
  Moon,
  RefreshCw,
  Settings,
  Sun,
  Table2,
  Terminal,
  TableProperties,
  X,
} from "lucide-react";
import type { DatabaseInfo, HealthResponse, ReadinessResponse, StudioPage } from "../types";
import { Badge, Select } from "./ui/Primitives";

interface NavItem {
  id: StudioPage;
  label: string;
  section: "Workspace" | "Developer" | "Operations";
  icon: React.ComponentType<{ className?: string }>;
}

const NAV_ITEMS: NavItem[] = [
  { id: "overview", label: "Overview", section: "Workspace", icon: LayoutDashboard },
  { id: "databases", label: "Databases", section: "Workspace", icon: Database },
  { id: "tables", label: "Tables", section: "Workspace", icon: Table2 },
  { id: "data-explorer", label: "Data Explorer", section: "Workspace", icon: TableProperties },
  { id: "sql-editor", label: "SQL Editor", section: "Developer", icon: Terminal },
  { id: "query-history", label: "Query History", section: "Developer", icon: History },
  { id: "connections", label: "API & Connections", section: "Developer", icon: Link2 },
  { id: "docs", label: "SDK Documentation", section: "Developer", icon: BookOpen },
  { id: "monitoring", label: "Monitoring", section: "Operations", icon: Activity },
  { id: "settings", label: "Settings", section: "Operations", icon: Settings },
];

const PAGE_TITLES: Record<StudioPage, { title: string; subtitle: string }> = {
  overview: {
    title: "Overview",
    subtitle: "Live QuickDB cluster metrics, storage telemetry, and quick workspace actions",
  },
  databases: {
    title: "Databases",
    subtitle: "Create, inspect schema relationships, export snapshots, or drop databases",
  },
  tables: {
    title: "Tables & Schemas",
    subtitle: "Inspect table schemas, SQL constraints, and B+ Tree secondary indexes",
  },
  "data-explorer": {
    title: "Data Explorer",
    subtitle: "Browse, insert, edit, and delete live table records with schema-aware inputs",
  },
  "sql-editor": {
    title: "SQL Workbench",
    subtitle: "Execute SQL queries, manage prepared statements, and run ACID transactions",
  },
  "query-history": {
    title: "Query History",
    subtitle: "Audited server query executions and latency records",
  },
  connections: {
    title: "API & Connections",
    subtitle: "HTTP REST endpoint, Wire protocol details, API keys, and quick SDK setup",
  },
  docs: {
    title: "SDK Documentation",
    subtitle: "Multi-language SDK guides, SQL syntax reference, and REST API catalog",
  },
  monitoring: {
    title: "Monitoring & Observability",
    subtitle: "Real /healthz and /readyz probes, buffer hit ratio, replication, and integrity",
  },
  settings: {
    title: "Settings & Administration",
    subtitle: "Theme, authentication, RBAC users, backups, server configuration, and cloud orgs",
  },
};

interface LayoutProps {
  page: StudioPage;
  onNavigate: (page: StudioPage) => void;
  databases: DatabaseInfo[];
  selectedDatabase: string;
  onSelectDatabase: (db: string) => void;
  health: HealthResponse | null;
  readiness: ReadinessResponse | null;
  isRefreshing: boolean;
  onRefresh: () => void;
  theme: "dark" | "light";
  onToggleTheme: () => void;
  authSubject?: string;
  onLogout?: () => void;
  children: React.ReactNode;
}

export function Layout({
  page,
  onNavigate,
  databases,
  selectedDatabase,
  onSelectDatabase,
  health,
  readiness,
  isRefreshing,
  onRefresh,
  theme,
  onToggleTheme,
  authSubject,
  onLogout,
  children,
}: LayoutProps) {
  const [collapsed, setCollapsed] = useState(false);
  const [mobileOpen, setMobileOpen] = useState(false);

  const isHealthy = health?.status === "ok";
  const isReady = readiness?.status === "ready" || readiness?.status === "ok" || isHealthy;

  const sections: Array<"Workspace" | "Developer" | "Operations"> = [
    "Workspace",
    "Developer",
    "Operations",
  ];

  const handleNavClick = (target: StudioPage) => {
    onNavigate(target);
    setMobileOpen(false);
  };

  const renderSidebarBody = (compact: boolean) => (
    <div className="flex h-full flex-col">
      <div className="flex h-16 items-center justify-between border-b border-slate-200/80 px-4 dark:border-slate-800/80">
        <div className="flex items-center gap-2.5 overflow-hidden">
          <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-xl bg-gradient-to-br from-cyan-400 via-blue-500 to-violet-600 text-xs font-bold text-white shadow-md shadow-blue-950/30">
            S
          </div>
          {!compact && (
            <div className="min-w-0">
              <p className="truncate text-sm font-bold tracking-tight text-slate-900 dark:text-white">
                QuickDB
              </p>
              <p className="truncate text-[10px] font-medium text-cyan-600 dark:text-cyan-400">
                One Database. Every Language.
              </p>
            </div>
          )}
        </div>
        <button
          type="button"
          onClick={() => setCollapsed((c) => !c)}
          className="hidden rounded-lg p-1.5 text-slate-400 hover:bg-slate-100 hover:text-slate-700 dark:hover:bg-white/5 dark:hover:text-slate-200 lg:inline-flex"
          aria-label={compact ? "Expand sidebar" : "Collapse sidebar"}
        >
          {compact ? <ChevronRight className="h-4 w-4" /> : <ChevronLeft className="h-4 w-4" />}
        </button>
        <button
          type="button"
          onClick={() => setMobileOpen(false)}
          className="rounded-lg p-1.5 text-slate-400 hover:bg-slate-100 dark:hover:bg-white/5 lg:hidden"
          aria-label="Close navigation menu"
        >
          <X className="h-4 w-4" />
        </button>
      </div>

      <nav className="flex-1 space-y-5 overflow-y-auto px-2.5 py-4">
        {sections.map((section) => {
          const items = NAV_ITEMS.filter((item) => item.section === section);
          return (
            <div key={section}>
              {!compact && (
                <p className="mb-1.5 px-2.5 text-[10px] font-semibold uppercase tracking-wider text-slate-400 dark:text-slate-500">
                  {section}
                </p>
              )}
              <div className="space-y-0.5">
                {items.map((item) => {
                  const Icon = item.icon;
                  const active = page === item.id;
                  return (
                    <button
                      key={item.id}
                      type="button"
                      onClick={() => handleNavClick(item.id)}
                      title={compact ? item.label : undefined}
                      className={`group flex w-full items-center gap-2.5 rounded-xl px-2.5 py-2 text-xs font-medium transition-all ${
                        active
                          ? "bg-gradient-to-r from-blue-600/15 via-indigo-500/15 to-violet-500/15 text-blue-700 ring-1 ring-blue-500/30 dark:text-cyan-300 dark:ring-cyan-400/25"
                          : "text-slate-600 hover:bg-slate-100 hover:text-slate-900 dark:text-slate-400 dark:hover:bg-white/5 dark:hover:text-slate-100"
                      } ${compact ? "justify-center" : ""}`}
                    >
                      <Icon
                        className={`h-4 w-4 shrink-0 ${
                          active
                            ? "text-blue-600 dark:text-cyan-400"
                            : "text-slate-400 group-hover:text-slate-700 dark:text-slate-500 dark:group-hover:text-slate-200"
                        }`}
                      />
                      {!compact && <span className="truncate">{item.label}</span>}
                    </button>
                  );
                })}
              </div>
            </div>
          );
        })}
      </nav>

      <div className="border-t border-slate-200/80 p-3 dark:border-slate-800/80">
        {!compact ? (
          <div className="rounded-xl border border-slate-200/80 bg-slate-50/80 p-2.5 dark:border-slate-800 dark:bg-[#090e18]">
            <div className="flex items-center justify-between">
              <span className="text-[11px] font-medium text-slate-600 dark:text-slate-300">
                Engine Status
              </span>
              <span className="inline-flex items-center gap-1.5 text-[11px] font-medium">
                <span
                  className={`h-2 w-2 rounded-full ${
                    isHealthy ? "bg-emerald-500 shadow-[0_0_8px_rgba(16,185,129,0.8)]" : "bg-rose-500"
                  }`}
                />
                <span className={isHealthy ? "text-emerald-600 dark:text-emerald-400" : "text-rose-500"}>
                  {isHealthy ? "Online" : "Offline"}
                </span>
              </span>
            </div>
            <p className="mt-1 truncate text-[10px] text-slate-500 dark:text-slate-400">
              {health ? `${health.engine} • v${health.version}` : "Connecting to Go engine..."}
            </p>
          </div>
        ) : (
          <div className="flex justify-center">
            <span
              title={isHealthy ? "Engine Online" : "Engine Offline"}
              className={`h-2.5 w-2.5 rounded-full ${isHealthy ? "bg-emerald-500" : "bg-rose-500"}`}
            />
          </div>
        )}
      </div>
    </div>
  );

  const meta = PAGE_TITLES[page];

  return (
    <div className="quickdb-studio-grid flex min-h-screen w-full text-slate-900 dark:text-slate-100">
      {/* Desktop Sidebar */}
      <aside
        className={`hidden shrink-0 border-r border-slate-200/80 bg-white/95 backdrop-blur-md transition-all duration-200 dark:border-slate-800/90 dark:bg-[#0a101c]/95 lg:block ${
          collapsed ? "w-[68px]" : "w-64"
        }`}
      >
        <div className="sticky top-0 h-screen">{renderSidebarBody(collapsed)}</div>
      </aside>

      {/* Mobile Drawer */}
      {mobileOpen && (
        <div className="fixed inset-0 z-50 flex lg:hidden">
          <div
            className="fixed inset-0 bg-slate-950/70 backdrop-blur-sm"
            onClick={() => setMobileOpen(false)}
          />
          <aside className="relative z-10 h-full w-72 border-r border-slate-200 bg-white dark:border-slate-800 dark:bg-[#0a101c]">
            {renderSidebarBody(false)}
          </aside>
        </div>
      )}

      {/* Main Content */}
      <div className="flex min-w-0 flex-1 flex-col">
        <header className="sticky top-0 z-30 flex flex-wrap items-center justify-between gap-3 border-b border-slate-200/80 bg-white/85 px-4 py-3 backdrop-blur-md dark:border-slate-800/80 dark:bg-[#090e18]/85 sm:px-6">
          <div className="flex min-w-0 items-center gap-3">
            <button
              type="button"
              onClick={() => setMobileOpen(true)}
              className="inline-flex h-9 w-9 items-center justify-center rounded-xl border border-slate-200 bg-white text-slate-700 hover:bg-slate-50 dark:border-slate-800 dark:bg-[#0f1726] dark:text-slate-200 lg:hidden"
              aria-label="Open menu"
            >
              <Menu className="h-4 w-4" />
            </button>
            <div className="min-w-0">
              <div className="flex items-center gap-2">
                <h1 className="truncate text-base font-semibold tracking-tight text-slate-900 dark:text-white">
                  {meta.title}
                </h1>
                <Badge tone={isReady ? "emerald" : "rose"} className="hidden sm:inline-flex">
                  {isReady ? "API Ready" : "Check Backend"}
                </Badge>
              </div>
              <p className="hidden truncate text-xs text-slate-500 dark:text-slate-400 sm:block">
                {meta.subtitle}
              </p>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <div className="w-40 sm:w-48">
              <Select
                aria-label="Active database"
                value={selectedDatabase}
                onChange={(e) => onSelectDatabase(e.target.value)}
              >
                {databases.length === 0 ? (
                  <option value="">No databases</option>
                ) : (
                  databases.map((db) => (
                    <option key={db.name} value={db.name}>
                      db: {db.name} ({db.tables} tables)
                    </option>
                  ))
                )}
              </Select>
            </div>

            <button
              type="button"
              onClick={onRefresh}
              disabled={isRefreshing}
              className="inline-flex h-9 items-center gap-1.5 rounded-lg border border-slate-300 bg-white px-2.5 text-xs font-medium text-slate-700 transition hover:bg-slate-50 disabled:opacity-50 dark:border-slate-700/90 dark:bg-[#0f1726] dark:text-slate-200 dark:hover:bg-[#152035]"
              title="Refresh data from backend"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${isRefreshing ? "animate-spin text-cyan-400" : ""}`} />
              <span className="hidden md:inline">Sync</span>
            </button>

            <button
              type="button"
              onClick={onToggleTheme}
              className="inline-flex h-9 w-9 items-center justify-center rounded-lg border border-slate-300 bg-white text-slate-700 transition hover:bg-slate-50 dark:border-slate-700/90 dark:bg-[#0f1726] dark:text-slate-200 dark:hover:bg-[#152035]"
              aria-label="Toggle Light/Dark theme"
              title={`Switch to ${theme === "dark" ? "light" : "dark"} mode`}
            >
              {theme === "dark" ? <Sun className="h-4 w-4 text-amber-400" /> : <Moon className="h-4 w-4 text-indigo-600" />}
            </button>

            {authSubject && onLogout && (
              <button
                type="button"
                onClick={onLogout}
                className="inline-flex h-9 items-center gap-1.5 rounded-lg border border-slate-300 bg-white px-2.5 text-xs font-medium text-slate-700 transition hover:border-rose-500/40 hover:text-rose-600 dark:border-slate-700/90 dark:bg-[#0f1726] dark:text-slate-200 dark:hover:text-rose-400"
                title={`Signed in as ${authSubject}`}
              >
                <LogOut className="h-3.5 w-3.5" />
                <span className="hidden sm:inline">{authSubject}</span>
              </button>
            )}
          </div>
        </header>

        <main className="mx-auto w-full max-w-[1600px] flex-1 p-4 sm:p-6">{children}</main>
      </div>
    </div>
  );
}
