import React, { useCallback, useEffect, useState } from "react";
import {
  Activity,
  ArrowRight,
  Clock,
  Database,
  HardDrive,
  Plus,
  Server,
  ShieldCheck,
  Table2,
  Terminal,
} from "lucide-react";
import type { QuickStudioClient } from "../api";
import { appConfig } from "../config";
import type {
  AuditEventItem,
  DatabaseInfo,
  HealthResponse,
  QueryHistoryEntry,
  ReadinessResponse,
  StorageUsageResponse,
  StudioPage,
} from "../types";
import { formatBytes, formatDurationSeconds, formatTimestamp } from "../utils/format";
import {
  Badge,
  Button,
  Card,
  CardHeader,
  CopyButton,
  EmptyState,
  ErrorBanner,
  Skeleton,
} from "../components/ui/Primitives";

interface OverviewViewProps {
  client: QuickStudioClient;
  health: HealthResponse | null;
  readiness: ReadinessResponse | null;
  databases: DatabaseInfo[];
  selectedDatabase: string;
  onSelectDatabase: (db: string) => void;
  onNavigate: (page: StudioPage) => void;
  recentQueries: QueryHistoryEntry[];
  isLoadingGlobal: boolean;
}

export function OverviewView({
  client,
  health,
  readiness,
  databases,
  selectedDatabase,
  onSelectDatabase,
  onNavigate,
  recentQueries,
  isLoadingGlobal,
}: OverviewViewProps) {
  const [storage, setStorage] = useState<StorageUsageResponse | null>(null);
  const [storageError, setStorageError] = useState<string>("");
  const [auditEvents, setAuditEvents] = useState<AuditEventItem[]>([]);
  const [history, setHistory] = useState<QueryHistoryEntry[]>(recentQueries);
  const [loadingExtras, setLoadingExtras] = useState(true);

  const loadOverviewExtras = useCallback(async () => {
    setLoadingExtras(true);
    setStorageError("");
    const [storageRes, auditRes, historyRes] = await Promise.allSettled([
      client.storageUsage(),
      client.auditEvents(8),
      client.queryHistory(),
    ]);

    if (storageRes.status === "fulfilled") {
      setStorage(storageRes.value);
    } else {
      setStorage(null);
      setStorageError(
        storageRes.reason instanceof Error ? storageRes.reason.message : "Storage endpoint unavailable",
      );
    }

    if (auditRes.status === "fulfilled") {
      setAuditEvents(auditRes.value.slice(0, 6));
    }

    if (historyRes.status === "fulfilled") {
      setHistory(historyRes.value.slice(0, 6));
    } else {
      setHistory(recentQueries.slice(0, 6));
    }
    setLoadingExtras(false);
  }, [client, recentQueries]);

  useEffect(() => {
    void loadOverviewExtras();
  }, [loadOverviewExtras]);

  useEffect(() => {
    if (recentQueries.length > 0) {
      setHistory(recentQueries.slice(0, 6));
    }
  }, [recentQueries]);

  const totalTables =
    health?.total_tables ?? databases.reduce((acc, db) => acc + (db.tables || 0), 0);
  const isHealthy = health?.status === "ok";
  const isReady = readiness?.status === "ready" || readiness?.status === "ok" || isHealthy;

  const bufferStats = health?.buffer_stats;
  const hitRate =
    bufferStats && bufferStats.hits + bufferStats.misses > 0
      ? `${((bufferStats.hits / (bufferStats.hits + bufferStats.misses)) * 100).toFixed(1)}%`
      : "No buffer reads yet";

  return (
    <div className="space-y-6">
      {/* Hero Banner & Quick Actions */}
      <Card className="overflow-hidden border-slate-200/90 bg-gradient-to-br from-white via-slate-50 to-blue-50/60 dark:border-slate-800 dark:from-[#0d1422] dark:via-[#0b1220] dark:to-[#111936]">
        <div className="flex flex-col justify-between gap-5 p-5 sm:flex-row sm:items-center sm:p-6">
          <div className="space-y-2">
            <div className="flex flex-wrap items-center gap-2">
              <Badge tone={isHealthy ? "emerald" : "rose"}>
                Server: {isHealthy ? "Online" : "Offline"}
              </Badge>
              <Badge tone={isReady ? "cyan" : "amber"}>
                API: {isReady ? "Ready" : "Not Ready"}
              </Badge>
              {health && (
                <Badge tone="violet">
                  {health.engine} v{health.version}
                </Badge>
              )}
            </div>
            <h2 className="text-xl font-bold tracking-tight text-slate-900 dark:text-white sm:text-2xl">
              QuickDB Control Plane
            </h2>
            <p className="max-w-2xl text-xs leading-5 text-slate-600 dark:text-slate-400">
              Manage databases, schemas, B+ Tree indexes, ACID SQL queries, and multi-language
              client access directly against your live Go storage engine.
            </p>
          </div>

          <div className="flex flex-wrap gap-2.5">
            <Button
              variant="primary"
              icon={<Plus className="h-3.5 w-3.5" />}
              onClick={() => onNavigate("databases")}
            >
              Create Database
            </Button>
            <Button
              variant="outline"
              icon={<Terminal className="h-3.5 w-3.5 text-cyan-500" />}
              onClick={() => onNavigate("sql-editor")}
            >
              Open SQL Editor
            </Button>
            <Button
              variant="outline"
              icon={<Table2 className="h-3.5 w-3.5 text-violet-500" />}
              onClick={() => onNavigate("tables")}
            >
              View Tables
            </Button>
          </div>
        </div>
      </Card>

      {/* Primary KPI Grid */}
      <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-4">
        <Card className="p-4">
          <div className="flex items-center justify-between">
            <span className="text-xs font-medium text-slate-500 dark:text-slate-400">
              Total Databases
            </span>
            <Database className="h-4 w-4 text-cyan-500" />
          </div>
          <div className="mt-2">
            {isLoadingGlobal && !health ? (
              <Skeleton className="h-7 w-16" />
            ) : (
              <p className="text-2xl font-bold tracking-tight">
                {health?.databases ?? databases.length}
              </p>
            )}
          </div>
          <p className="mt-1 text-[11px] text-slate-500 dark:text-slate-400">
            Active workspace: <span className="font-mono">{selectedDatabase || "none"}</span>
          </p>
        </Card>

        <Card className="p-4">
          <div className="flex items-center justify-between">
            <span className="text-xs font-medium text-slate-500 dark:text-slate-400">
              Total Tables
            </span>
            <Table2 className="h-4 w-4 text-blue-500" />
          </div>
          <div className="mt-2">
            {isLoadingGlobal && !health ? (
              <Skeleton className="h-7 w-16" />
            ) : (
              <p className="text-2xl font-bold tracking-tight">{totalTables}</p>
            )}
          </div>
          <p className="mt-1 text-[11px] text-slate-500 dark:text-slate-400">
            Total records:{" "}
            <span className="font-mono font-semibold">
              {health?.total_records !== undefined ? health.total_records.toLocaleString() : "Unavailable"}
            </span>
          </p>
        </Card>

        <Card className="p-4">
          <div className="flex items-center justify-between">
            <span className="text-xs font-medium text-slate-500 dark:text-slate-400">
              Server Uptime & LSN
            </span>
            <Clock className="h-4 w-4 text-violet-500" />
          </div>
          <div className="mt-2">
            {isLoadingGlobal && !health ? (
              <Skeleton className="h-7 w-24" />
            ) : (
              <p className="text-2xl font-bold tracking-tight">
                {formatDurationSeconds(health?.uptime_seconds)}
              </p>
            )}
          </div>
          <p className="mt-1 text-[11px] text-slate-500 dark:text-slate-400">
            WAL Last LSN: <span className="font-mono">{health?.last_lsn ?? "Unavailable"}</span>
          </p>
        </Card>

        <Card className="p-4">
          <div className="flex items-center justify-between">
            <span className="text-xs font-medium text-slate-500 dark:text-slate-400">
              Storage Footprint
            </span>
            <HardDrive className="h-4 w-4 text-emerald-500" />
          </div>
          <div className="mt-2">
            {loadingExtras && !storage ? (
              <Skeleton className="h-7 w-24" />
            ) : (
              <p className="text-2xl font-bold tracking-tight">
                {storage ? formatBytes(storage.total_bytes) : "Unavailable"}
              </p>
            )}
          </div>
          <p className="mt-1 text-[11px] text-slate-500 dark:text-slate-400">
            {storage
              ? `Data ${formatBytes(storage.data_bytes)} • WAL ${formatBytes(storage.wal_bytes)}`
              : storageError || "Inspectable via /api/v1/admin/storage"}
          </p>
        </Card>
      </div>

      {/* Main Split: Databases & Connection Info */}
      <div className="grid gap-6 lg:grid-cols-12">
        <Card className="lg:col-span-7">
          <CardHeader
            title="Databases"
            subtitle="Click a database to make it active across SQL Editor and Table views"
            action={
              <Button
                size="sm"
                variant="ghost"
                onClick={() => onNavigate("databases")}
                icon={<ArrowRight className="h-3.5 w-3.5" />}
              >
                Manage All
              </Button>
            }
          />
          <div className="p-4">
            {databases.length === 0 ? (
              <EmptyState
                icon={<Database className="h-5 w-5" />}
                title="No databases found"
                description="Create your first database to define SQL tables, indexes, and records."
                action={
                  <Button variant="primary" size="sm" onClick={() => onNavigate("databases")}>
                    Create Database
                  </Button>
                }
              />
            ) : (
              <div className="grid gap-2.5 sm:grid-cols-2">
                {databases.map((db) => {
                  const active = db.name === selectedDatabase;
                  return (
                    <button
                      key={db.name}
                      type="button"
                      onClick={() => {
                        onSelectDatabase(db.name);
                        onNavigate("tables");
                      }}
                      className={`flex items-center justify-between rounded-xl border p-3.5 text-left transition-all ${
                        active
                          ? "border-cyan-500/45 bg-cyan-500/5 ring-1 ring-cyan-500/20"
                          : "border-slate-200/80 hover:border-slate-300 hover:bg-slate-50 dark:border-slate-800 dark:hover:border-slate-700 dark:hover:bg-white/[0.02]"
                      }`}
                    >
                      <div className="min-w-0">
                        <div className="flex items-center gap-2">
                          <span className="truncate font-mono text-xs font-semibold">
                            {db.name}
                          </span>
                          {active && <Badge tone="cyan">Active</Badge>}
                        </div>
                        <p className="mt-1 text-[11px] text-slate-500 dark:text-slate-400">
                          {db.tables} {db.tables === 1 ? "table" : "tables"}
                          {db.created_at ? ` • Created ${formatTimestamp(db.created_at)}` : ""}
                        </p>
                      </div>
                      <ArrowRight className="h-4 w-4 shrink-0 text-slate-400" />
                    </button>
                  );
                })}
              </div>
            )}
          </div>
        </Card>

        <Card className="lg:col-span-5">
          <CardHeader
            title="Connection & Runtime Health"
            subtitle="Live endpoints and buffer pool indicators"
            action={
              <Button size="sm" variant="outline" onClick={() => onNavigate("connections")}>
                API & Keys
              </Button>
            }
          />
          <div className="space-y-3 p-4 text-xs">
            <div className="flex items-center justify-between rounded-xl border border-slate-200/80 bg-slate-50/70 px-3.5 py-2.5 dark:border-slate-800 dark:bg-[#090e18]">
              <div>
                <p className="text-[11px] text-slate-500 dark:text-slate-400">HTTP REST API</p>
                <p className="font-mono font-medium">{appConfig.displayHttpUrl}</p>
              </div>
              <CopyButton text={appConfig.displayHttpUrl} />
            </div>

            <div className="flex items-center justify-between rounded-xl border border-slate-200/80 bg-slate-50/70 px-3.5 py-2.5 dark:border-slate-800 dark:bg-[#090e18]">
              <div>
                <p className="text-[11px] text-slate-500 dark:text-slate-400">Wire Protocol</p>
                <p className="font-mono font-medium">
                  {appConfig.wireHost}:{appConfig.wirePort}
                </p>
              </div>
              <CopyButton text={`${appConfig.wireHost}:${appConfig.wirePort}`} />
            </div>

            <div className="grid grid-cols-2 gap-2.5 pt-1">
              <div className="rounded-xl border border-slate-200/80 p-3 dark:border-slate-800">
                <div className="flex items-center gap-1.5 text-[11px] text-slate-500 dark:text-slate-400">
                  <ShieldCheck className="h-3.5 w-3.5 text-emerald-500" />
                  <span>/healthz & /readyz</span>
                </div>
                <p className="mt-1 font-semibold">
                  {isHealthy && isReady ? "Healthy & Ready" : health?.status ?? "Unavailable"}
                </p>
              </div>

              <div className="rounded-xl border border-slate-200/80 p-3 dark:border-slate-800">
                <div className="flex items-center gap-1.5 text-[11px] text-slate-500 dark:text-slate-400">
                  <Server className="h-3.5 w-3.5 text-cyan-500" />
                  <span>Buffer Hit Rate</span>
                </div>
                <p className="mt-1 font-semibold">{hitRate}</p>
              </div>
            </div>

            {storageError && <ErrorBanner message={`Storage detail: ${storageError}`} />}
          </div>
        </Card>
      </div>

      {/* Recent Queries & Recent Audit Activity */}
      <div className="grid gap-6 lg:grid-cols-2">
        <Card>
          <CardHeader
            title="Recent SQL Queries"
            subtitle="Persisted execution log from the Go backend"
            action={
              <Button size="sm" variant="ghost" onClick={() => onNavigate("query-history")}>
                Full History
              </Button>
            }
          />
          <div className="p-4">
            {loadingExtras && history.length === 0 ? (
              <div className="space-y-2.5">
                <Skeleton className="h-11 w-full" />
                <Skeleton className="h-11 w-full" />
                <Skeleton className="h-11 w-full" />
              </div>
            ) : history.length === 0 ? (
              <EmptyState
                icon={<Terminal className="h-5 w-5" />}
                title="No queries recorded yet"
                description="Run a query in the SQL Editor to inspect execution timing and query plans here."
                action={
                  <Button size="sm" variant="outline" onClick={() => onNavigate("sql-editor")}>
                    Launch SQL Workbench
                  </Button>
                }
              />
            ) : (
              <div className="space-y-2">
                {history.map((entry) => (
                  <div
                    key={entry.id}
                    className="rounded-xl border border-slate-200/80 px-3.5 py-2.5 dark:border-slate-800"
                  >
                    <div className="flex items-center justify-between gap-2">
                      <div className="flex items-center gap-2">
                        <Badge tone={entry.status === "ok" ? "emerald" : "rose"}>
                          {entry.status}
                        </Badge>
                        <span className="font-mono text-[11px] text-slate-500 dark:text-slate-400">
                          {entry.database || "default"}
                        </span>
                      </div>
                      <span className="font-mono text-[11px] text-slate-500 dark:text-slate-400">
                        {entry.duration_ms.toFixed(2)} ms
                      </span>
                    </div>
                    <p className="mt-1.5 truncate font-mono text-xs text-slate-800 dark:text-slate-200">
                      {entry.sql}
                    </p>
                  </div>
                ))}
              </div>
            )}
          </div>
        </Card>

        <Card>
          <CardHeader
            title="Recent Database Activity"
            subtitle="Live events from /api/v1/admin/audit"
            action={
              <Button size="sm" variant="ghost" onClick={() => onNavigate("monitoring")}>
                Observability
              </Button>
            }
          />
          <div className="p-4">
            {loadingExtras && auditEvents.length === 0 ? (
              <div className="space-y-2.5">
                <Skeleton className="h-11 w-full" />
                <Skeleton className="h-11 w-full" />
                <Skeleton className="h-11 w-full" />
              </div>
            ) : auditEvents.length === 0 ? (
              <EmptyState
                icon={<Activity className="h-5 w-5" />}
                title="No audit events exposed"
                description="Server audit activity will appear here once operations execute or admin access is authenticated."
              />
            ) : (
              <div className="space-y-2">
                {auditEvents.map((ev, idx) => (
                  <div
                    key={`${ev.timestamp}-${idx}`}
                    className="flex items-center justify-between gap-3 rounded-xl border border-slate-200/80 px-3.5 py-2.5 text-xs dark:border-slate-800"
                  >
                    <div className="min-w-0">
                      <div className="flex items-center gap-2">
                        <Badge tone={ev.outcome === "ok" || ev.outcome === "success" ? "cyan" : "amber"}>
                          {ev.action}
                        </Badge>
                        {ev.database && (
                          <span className="font-mono text-[11px] text-slate-500">{ev.database}</span>
                        )}
                      </div>
                      <p className="mt-1 truncate text-[11px] text-slate-500 dark:text-slate-400">
                        {ev.actor} {ev.resource ? `• ${ev.resource}` : ""}
                      </p>
                    </div>
                    <span className="shrink-0 text-[10px] text-slate-400">
                      {formatTimestamp(ev.timestamp)}
                    </span>
                  </div>
                ))}
              </div>
            )}
          </div>
        </Card>
      </div>
    </div>
  );
}
