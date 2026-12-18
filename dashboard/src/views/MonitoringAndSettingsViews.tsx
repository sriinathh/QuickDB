import React, { useCallback, useEffect, useState } from "react";
import {
  Activity,
  Archive,
  CheckCircle2,
  Cloud,
  DatabaseBackup,
  HardDrive,
  Info,
  Lock,
  Moon,
  Plus,
  RefreshCw,
  Server,
  ShieldAlert,
  ShieldCheck,
  Sun,
  Trash2,
  Users,
} from "lucide-react";
import {
  Area,
  AreaChart,
  CartesianGrid,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from "recharts";
import type { QuickStudioClient } from "../api";
import { useToast } from "../components/ui/ToastProvider";
import type {
  AuditEventItem,
  AuthStatus,
  BackupItem,
  CloudOrganization,
  CloudPlan,
  HealthResponse,
  IntegrityResponse,
  MonitoringResponse,
  ReadinessResponse,
  ReplicationStatusResponse,
  ServerConfigResponse,
  StorageUsageResponse,
  TransactionItem,
  UserItem,
} from "../types";
import { formatBytes, formatDurationSeconds, formatTimestamp } from "../utils/format";
import {
  Badge,
  Button,
  Card,
  CardHeader,
  ConfirmDialog,
  EmptyState,
  ErrorBanner,
  Input,
  Select,
  Skeleton,
} from "../components/ui/Primitives";

interface MonitoringViewProps {
  client: QuickStudioClient;
  health: HealthResponse | null;
  readiness: ReadinessResponse | null;
}

export function MonitoringView({ client, health, readiness }: MonitoringViewProps) {
  const toast = useToast();
  const [monitoring, setMonitoring] = useState<MonitoringResponse | null>(null);
  const [storage, setStorage] = useState<StorageUsageResponse | null>(null);
  const [replication, setReplication] = useState<ReplicationStatusResponse | null>(null);
  const [transactions, setTransactions] = useState<TransactionItem[]>([]);
  const [auditEvents, setAuditEvents] = useState<AuditEventItem[]>([]);
  const [integrity, setIntegrity] = useState<IntegrityResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [checkingIntegrity, setCheckingIntegrity] = useState(false);
  const [checkpointing, setCheckpointing] = useState(false);
  const [error, setError] = useState("");

  const loadMonitoring = useCallback(async () => {
    setLoading(true);
    setError("");
    const [monRes, stRes, repRes, txnRes, audRes] = await Promise.allSettled([
      client.monitoring(),
      client.storageUsage(),
      client.replicationStatus(),
      client.listTransactions(),
      client.auditEvents(15),
    ]);

    if (monRes.status === "fulfilled") {
      setMonitoring(monRes.value);
    } else {
      setError(monRes.reason instanceof Error ? monRes.reason.message : "Monitoring endpoint unavailable");
    }
    if (stRes.status === "fulfilled") setStorage(stRes.value);
    if (repRes.status === "fulfilled") setReplication(repRes.value);
    if (txnRes.status === "fulfilled") setTransactions(txnRes.value);
    if (audRes.status === "fulfilled") setAuditEvents(audRes.value);
    setLoading(false);
  }, [client]);

  useEffect(() => {
    void loadMonitoring();
  }, [loadMonitoring]);

  const handleCheckpoint = async () => {
    if (checkpointing) return;
    setCheckpointing(true);
    try {
      await client.checkpoint();
      toast.success("WAL checkpoint completed", "Flushed WAL buffers to durable storage.");
      await loadMonitoring();
    } catch (err) {
      toast.error("Checkpoint failed", err instanceof Error ? err.message : "Unknown error");
    } finally {
      setCheckpointing(false);
    }
  };

  const handleIntegrityCheck = async () => {
    if (checkingIntegrity) return;
    setCheckingIntegrity(true);
    try {
      const res = await client.integrity();
      setIntegrity(res);
      if (res.valid) {
        toast.success("CRC32 integrity valid", `${res.records_checked} records across ${res.files_checked} files verified.`);
      } else {
        toast.error("Integrity warning", `${res.errors?.length ?? 0} issues reported.`);
      }
    } catch (err) {
      toast.error("Integrity check failed", err instanceof Error ? err.message : "Unknown error");
    } finally {
      setCheckingIntegrity(false);
    }
  };

  const currentHealth = monitoring?.current ?? health;
  const chartData = (monitoring?.samples ?? []).map((s) => ({
    time: new Date(s.timestamp).toLocaleTimeString(),
    latency: Number(s.avg_latency_ms.toFixed(2)),
    requests: s.request_count,
    errors: s.error_count,
    hits: s.buffer_hits,
    misses: s.buffer_misses,
  }));

  return (
    <div className="space-y-6">
      {error && <ErrorBanner message={error} onRetry={() => void loadMonitoring()} />}

      {/* Probe Cards */}
      <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-4">
        <Card className="p-4">
          <div className="flex items-center justify-between">
            <span className="text-xs text-slate-500">GET /healthz</span>
            <ShieldCheck className="h-4 w-4 text-emerald-500" />
          </div>
          <p className="mt-2 text-lg font-bold">
            {currentHealth?.status === "ok" ? "Healthy (ok)" : currentHealth?.status ?? "Offline"}
          </p>
          <p className="mt-1 text-[11px] text-slate-500">
            Uptime: {formatDurationSeconds(currentHealth?.uptime_seconds)}
          </p>
        </Card>

        <Card className="p-4">
          <div className="flex items-center justify-between">
            <span className="text-xs text-slate-500">GET /readyz</span>
            <Activity className="h-4 w-4 text-cyan-500" />
          </div>
          <p className="mt-2 text-lg font-bold">
            {readiness?.status ? `Ready (${readiness.status})` : "Unavailable"}
          </p>
          <p className="mt-1 text-[11px] text-slate-500">
            WAL LSN: {currentHealth?.last_lsn ?? "Unavailable"}
          </p>
        </Card>

        <Card className="p-4">
          <div className="flex items-center justify-between">
            <span className="text-xs text-slate-500">Buffer Pool</span>
            <Server className="h-4 w-4 text-blue-500" />
          </div>
          <p className="mt-2 text-lg font-bold">
            {currentHealth?.buffer_stats
              ? `${currentHealth.buffer_stats.size} / ${currentHealth.buffer_stats.capacity}`
              : "Unavailable"}
          </p>
          <p className="mt-1 text-[11px] text-slate-500">
            {currentHealth?.buffer_stats
              ? `Hits ${currentHealth.buffer_stats.hits} • Misses ${currentHealth.buffer_stats.misses}`
              : "No stats exposed"}
          </p>
        </Card>

        <Card className="p-4">
          <div className="flex items-center justify-between">
            <span className="text-xs text-slate-500">Replication & TXNs</span>
            <HardDrive className="h-4 w-4 text-violet-500" />
          </div>
          <p className="mt-2 text-lg font-bold">{replication?.role ?? "Standalone"}</p>
          <p className="mt-1 text-[11px] text-slate-500">
            Active transactions: {transactions.length}
          </p>
        </Card>
      </div>

      {/* Explicit Truth Notice for OS Telemetry */}
      <div className="flex items-start gap-3 rounded-2xl border border-amber-500/30 bg-amber-500/10 p-4 text-xs text-amber-800 dark:text-amber-300">
        <Info className="mt-0.5 h-4 w-4 shrink-0" />
        <div>
          <p className="font-semibold">Hardware Telemetry Scope</p>
          <p className="mt-0.5 leading-5">
            Host CPU %, system RAM usage, and raw disk IOPS are not exposed by the Go backend
            endpoints (<code className="font-mono">/healthz</code>,{" "}
            <code className="font-mono">/readyz</code>,{" "}
            <code className="font-mono">/api/v1/admin/monitoring</code>), so those hardware
            counters are intentionally omitted rather than simulated.
          </p>
        </div>
      </div>

      {/* Charts + Maintenance Actions */}
      <div className="grid gap-6 lg:grid-cols-12">
        <Card className="lg:col-span-8">
          <CardHeader
            title="Live Request Latency & Volume"
            subtitle="Time-series metrics sampled from /api/v1/admin/monitoring"
            action={
              <Button
                size="sm"
                variant="outline"
                onClick={() => void loadMonitoring()}
                icon={<RefreshCw className="h-3.5 w-3.5" />}
              >
                Refresh
              </Button>
            }
          />
          <div className="h-72 p-4">
            {loading ? (
              <Skeleton className="h-full w-full" />
            ) : chartData.length === 0 ? (
              <EmptyState
                icon={<Activity className="h-5 w-5" />}
                title="No metric samples yet"
                description="Metrics accumulate automatically as requests arrive at the Go backend."
              />
            ) : (
              <ResponsiveContainer width="100%" height="100%">
                <AreaChart data={chartData}>
                  <defs>
                    <linearGradient id="latencyGrad" x1="0" y1="0" x2="0" y2="1">
                      <stop offset="5%" stopColor="#06b6d4" stopOpacity={0.35} />
                      <stop offset="95%" stopColor="#06b6d4" stopOpacity={0} />
                    </linearGradient>
                  </defs>
                  <CartesianGrid strokeDasharray="3 3" stroke="rgba(148,163,184,0.15)" />
                  <XAxis dataKey="time" tick={{ fontSize: 10 }} stroke="#64748b" />
                  <YAxis tick={{ fontSize: 10 }} stroke="#64748b" />
                  <Tooltip
                    contentStyle={{
                      backgroundColor: "#0f172a",
                      border: "1px solid #1e293b",
                      borderRadius: "10px",
                      fontSize: "12px",
                    }}
                  />
                  <Area
                    type="monotone"
                    dataKey="latency"
                    name="Avg Latency (ms)"
                    stroke="#06b6d4"
                    fillOpacity={1}
                    fill="url(#latencyGrad)"
                  />
                </AreaChart>
              </ResponsiveContainer>
            )}
          </div>
        </Card>

        <Card className="lg:col-span-4">
          <CardHeader
            title="Engine Diagnostics & Storage"
            subtitle="WAL checkpointing, CRC32 verification, and byte usage"
          />
          <div className="space-y-4 p-4 text-xs">
            <div className="flex flex-col gap-2">
              <Button
                variant="outline"
                loading={checkpointing}
                onClick={handleCheckpoint}
                icon={<DatabaseBackup className="h-3.5 w-3.5" />}
              >
                Trigger WAL Checkpoint
              </Button>
              <Button
                variant="primary"
                loading={checkingIntegrity}
                onClick={handleIntegrityCheck}
                icon={<ShieldCheck className="h-3.5 w-3.5" />}
              >
                Verify CRC32 Integrity
              </Button>
            </div>

            {integrity && (
              <div
                className={`rounded-xl border p-3 ${
                  integrity.valid
                    ? "border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                    : "border-rose-500/35 bg-rose-500/10 text-rose-700 dark:text-rose-300"
                }`}
              >
                <p className="font-semibold">
                  {integrity.valid ? "All checksums passed" : "Checksum mismatch detected"}
                </p>
                <p className="mt-1 text-[11px]">
                  Files: {integrity.files_checked} • Records: {integrity.records_checked}
                </p>
              </div>
            )}

            <div className="space-y-2 rounded-xl border border-slate-200/80 p-3 dark:border-slate-800">
              <p className="font-semibold">Storage Breakdown</p>
              {storage ? (
                <div className="space-y-1 text-[11px] text-slate-600 dark:text-slate-400">
                  <div className="flex justify-between">
                    <span>Total Size</span>
                    <span className="font-mono">{formatBytes(storage.total_bytes)}</span>
                  </div>
                  <div className="flex justify-between">
                    <span>Table Data</span>
                    <span className="font-mono">{formatBytes(storage.data_bytes)}</span>
                  </div>
                  <div className="flex justify-between">
                    <span>B+ Tree Indexes</span>
                    <span className="font-mono">{formatBytes(storage.index_bytes)}</span>
                  </div>
                  <div className="flex justify-between">
                    <span>Write-Ahead Log</span>
                    <span className="font-mono">{formatBytes(storage.wal_bytes)}</span>
                  </div>
                </div>
              ) : (
                <p className="text-[11px] text-slate-500">Storage breakdown unavailable.</p>
              )}
            </div>
          </div>
        </Card>
      </div>

      {/* Audit Log */}
      <Card>
        <CardHeader
          title="Security & Query Audit Log"
          subtitle="Latest events recorded by /api/v1/admin/audit"
        />
        <div className="p-4">
          {auditEvents.length === 0 ? (
            <EmptyState
              icon={<ShieldAlert className="h-5 w-5" />}
              title="No audit events returned"
              description="Operations and authentication activity will appear here as events occur."
            />
          ) : (
            <div className="overflow-x-auto rounded-xl border border-slate-200/80 dark:border-slate-800">
              <table className="w-full text-left text-xs">
                <thead className="bg-slate-50 text-[11px] text-slate-500 dark:bg-[#090e18] dark:text-slate-400">
                  <tr>
                    <th className="px-3.5 py-2.5">Action</th>
                    <th className="px-3.5 py-2.5">Actor</th>
                    <th className="px-3.5 py-2.5">Database / Resource</th>
                    <th className="px-3.5 py-2.5">Outcome</th>
                    <th className="px-3.5 py-2.5">Time</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-200/70 dark:divide-slate-800">
                  {auditEvents.map((ev, idx) => (
                    <tr key={`${ev.timestamp}-${idx}`}>
                      <td className="px-3.5 py-2.5 font-mono font-medium">{ev.action}</td>
                      <td className="px-3.5 py-2.5">{ev.actor}</td>
                      <td className="px-3.5 py-2.5 font-mono text-[11px]">
                        {ev.database || ev.resource || "—"}
                      </td>
                      <td className="px-3.5 py-2.5">
                        <Badge tone={ev.outcome === "ok" || ev.outcome === "success" ? "emerald" : "amber"}>
                          {ev.outcome}
                        </Badge>
                      </td>
                      <td className="px-3.5 py-2.5 text-[11px] text-slate-500">
                        {formatTimestamp(ev.timestamp)}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      </Card>
    </div>
  );
}

interface SettingsViewProps {
  client: QuickStudioClient;
  theme: "dark" | "light";
  onToggleTheme: () => void;
  authStatus: AuthStatus | null;
  authSubject: string;
  authRole: string;
  onDatabasesChanged: () => Promise<void>;
}

export function SettingsView({
  client,
  theme,
  onToggleTheme,
  authStatus,
  authSubject,
  authRole,
  onDatabasesChanged,
}: SettingsViewProps) {
  const toast = useToast();
  const [config, setConfig] = useState<ServerConfigResponse | null>(null);
  const [users, setUsers] = useState<UserItem[]>([]);
  const [backups, setBackups] = useState<BackupItem[]>([]);
  const [plans, setPlans] = useState<CloudPlan[]>([]);
  const [orgs, setOrgs] = useState<CloudOrganization[]>([]);
  const [loading, setLoading] = useState(true);

  // User creation
  const [newUsername, setNewUsername] = useState("");
  const [newPassword, setNewPassword] = useState("");
  const [newRole, setNewRole] = useState("developer");
  const [creatingUser, setCreatingUser] = useState(false);
  const [confirmDeleteUser, setConfirmDeleteUser] = useState<string | null>(null);
  const [deletingUser, setDeletingUser] = useState(false);

  // Backups
  const [creatingBackup, setCreatingBackup] = useState(false);
  const [confirmRestoreId, setConfirmRestoreId] = useState<string | null>(null);
  const [restoring, setRestoring] = useState(false);

  const loadSettingsData = useCallback(async () => {
    setLoading(true);
    const [cfgRes, usersRes, bkpRes, planRes, orgRes] = await Promise.allSettled([
      client.serverConfig(),
      client.listUsers(),
      client.listBackups(),
      client.cloudPlans(),
      client.listOrgs(),
    ]);
    if (cfgRes.status === "fulfilled") setConfig(cfgRes.value);
    if (usersRes.status === "fulfilled") setUsers(usersRes.value);
    if (bkpRes.status === "fulfilled") setBackups(bkpRes.value);
    if (planRes.status === "fulfilled") setPlans(planRes.value);
    if (orgRes.status === "fulfilled") setOrgs(orgRes.value);
    setLoading(false);
  }, [client]);

  useEffect(() => {
    void loadSettingsData();
  }, [loadSettingsData]);

  const handleCreateUser = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!newUsername.trim() || !newPassword || creatingUser) return;
    setCreatingUser(true);
    try {
      await client.createUser(newUsername.trim(), newPassword, newRole, ["*"]);
      toast.success("User created", `Provisioned RBAC user "${newUsername.trim()}".`);
      setNewUsername("");
      setNewPassword("");
      await loadSettingsData();
    } catch (err) {
      toast.error("Create user failed", err instanceof Error ? err.message : "Unknown error");
    } finally {
      setCreatingUser(false);
    }
  };

  const handleDeleteUser = async () => {
    if (!confirmDeleteUser || deletingUser) return;
    setDeletingUser(true);
    try {
      await client.deleteUser(confirmDeleteUser);
      toast.success("User deleted", `Removed user "${confirmDeleteUser}".`);
      setConfirmDeleteUser(null);
      await loadSettingsData();
    } catch (err) {
      toast.error("Delete user failed", err instanceof Error ? err.message : "Unknown error");
    } finally {
      setDeletingUser(false);
    }
  };

  const handleCreateBackup = async () => {
    if (creatingBackup) return;
    setCreatingBackup(true);
    try {
      const bkp = await client.createBackup();
      toast.success("Backup created", `Snapshot ${bkp.id} (${formatBytes(bkp.size_bytes)}) saved.`);
      await loadSettingsData();
    } catch (err) {
      toast.error("Backup failed", err instanceof Error ? err.message : "Unknown error");
    } finally {
      setCreatingBackup(false);
    }
  };

  const handleRestoreConfirmed = async () => {
    if (!confirmRestoreId || restoring) return;
    setRestoring(true);
    try {
      await client.restoreBackup(confirmRestoreId);
      toast.success("Backup restored", `Restored server state from "${confirmRestoreId}".`);
      setConfirmRestoreId(null);
      await onDatabasesChanged();
    } catch (err) {
      toast.error("Restore failed", err instanceof Error ? err.message : "Unknown error");
    } finally {
      setRestoring(false);
    }
  };

  return (
    <div className="space-y-6">
      {/* Appearance & Account Summary */}
      <div className="grid gap-6 md:grid-cols-2">
        <Card>
          <CardHeader
            title="Appearance & Theme"
            subtitle="Switch between Dark Navy Developer mode and crisp Light mode"
          />
          <div className="flex items-center justify-between p-5">
            <div>
              <p className="text-xs font-semibold">
                Current Theme: {theme === "dark" ? "Dark Developer Navy" : "Light Studio"}
              </p>
              <p className="mt-1 text-[11px] text-slate-500 dark:text-slate-400">
                Preference persists in browser storage.
              </p>
            </div>
            <Button
              variant="outline"
              onClick={onToggleTheme}
              icon={theme === "dark" ? <Sun className="h-4 w-4 text-amber-400" /> : <Moon className="h-4 w-4 text-indigo-600" />}
            >
              Switch to {theme === "dark" ? "Light" : "Dark"}
            </Button>
          </div>
        </Card>

        <Card>
          <CardHeader
            title="Authentication Status"
            subtitle="Live session and RBAC mode reported by /api/v1/auth/status"
          />
          <div className="space-y-2 p-5 text-xs">
            <div className="flex items-center justify-between">
              <span className="text-slate-500">Auth Enforcement</span>
              <Badge tone={authStatus?.auth_enabled ? "emerald" : "amber"}>
                {authStatus?.auth_enabled ? "Enabled (JWT / API Key)" : "Open Local Mode"}
              </Badge>
            </div>
            <div className="flex items-center justify-between">
              <span className="text-slate-500">Active Subject</span>
              <span className="font-mono font-semibold">{authSubject || "anonymous (local)"}</span>
            </div>
            <div className="flex items-center justify-between">
              <span className="text-slate-500">Role</span>
              <span className="font-mono">{authRole || "unauthenticated"}</span>
            </div>
          </div>
        </Card>
      </div>

      {/* RBAC Users Management */}
      <Card>
        <CardHeader
          title="Users & RBAC"
          subtitle="Manage server principals via /api/v1/users"
          action={<Users className="h-4 w-4 text-cyan-500" />}
        />
        <div className="space-y-4 p-4">
          <form
            onSubmit={handleCreateUser}
            className="grid gap-3 rounded-xl border border-slate-200/80 bg-slate-50/70 p-3.5 dark:border-slate-800 dark:bg-[#090e18] md:grid-cols-12"
          >
            <div className="md:col-span-4">
              <Input
                placeholder="Username"
                value={newUsername}
                onChange={(e) => setNewUsername(e.target.value)}
                required
              />
            </div>
            <div className="md:col-span-4">
              <Input
                type="password"
                placeholder="Password"
                value={newPassword}
                onChange={(e) => setNewPassword(e.target.value)}
                required
              />
            </div>
            <div className="md:col-span-2">
              <Select value={newRole} onChange={(e) => setNewRole(e.target.value)}>
                <option value="admin">admin</option>
                <option value="developer">developer</option>
                <option value="readonly">readonly</option>
              </Select>
            </div>
            <div className="md:col-span-2">
              <Button
                type="submit"
                variant="primary"
                loading={creatingUser}
                className="w-full"
                icon={<Plus className="h-3.5 w-3.5" />}
              >
                Add User
              </Button>
            </div>
          </form>

          {loading ? (
            <Skeleton className="h-20 w-full" />
          ) : users.length === 0 ? (
            <EmptyState
              icon={<Lock className="h-5 w-5" />}
              title="No RBAC users configured"
              description="Add a user above or keep auth disabled for local development."
            />
          ) : (
            <div className="overflow-x-auto rounded-xl border border-slate-200/80 dark:border-slate-800">
              <table className="w-full text-left text-xs">
                <thead className="bg-slate-50 text-[11px] text-slate-500 dark:bg-[#090e18] dark:text-slate-400">
                  <tr>
                    <th className="px-3.5 py-2.5">Username</th>
                    <th className="px-3.5 py-2.5">Role</th>
                    <th className="px-3.5 py-2.5">Allowed Databases</th>
                    <th className="px-3.5 py-2.5">Created</th>
                    <th className="px-3.5 py-2.5 text-right">Action</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-200/70 dark:divide-slate-800">
                  {users.map((u) => (
                    <tr key={u.username}>
                      <td className="px-3.5 py-2.5 font-mono font-semibold">{u.username}</td>
                      <td className="px-3.5 py-2.5">
                        <Badge tone="violet">{u.role}</Badge>
                      </td>
                      <td className="px-3.5 py-2.5 font-mono text-[11px]">
                        {(u.allowed_databases ?? ["*"]).join(", ")}
                      </td>
                      <td className="px-3.5 py-2.5 text-[11px] text-slate-500">
                        {formatTimestamp(u.created_at)}
                      </td>
                      <td className="px-3.5 py-2.5 text-right">
                        <Button
                          size="sm"
                          variant="danger"
                          onClick={() => setConfirmDeleteUser(u.username)}
                          icon={<Trash2 className="h-3 w-3" />}
                        >
                          Remove
                        </Button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      </Card>

      {/* Backups & Server Config */}
      <div className="grid gap-6 lg:grid-cols-2">
        <Card>
          <CardHeader
            title="Backup & Restore"
            subtitle="Create and restore .tar.gz storage archives"
            action={
              <Button
                size="sm"
                variant="primary"
                loading={creatingBackup}
                onClick={handleCreateBackup}
                icon={<Archive className="h-3.5 w-3.5" />}
              >
                Create Backup
              </Button>
            }
          />
          <div className="p-4">
            {backups.length === 0 ? (
              <EmptyState
                icon={<Archive className="h-5 w-5" />}
                title="No backups yet"
                description="Create a portable archive snapshot of all QuickDB tables and WAL data."
              />
            ) : (
              <div className="space-y-2">
                {backups.map((b) => (
                  <div
                    key={b.id}
                    className="flex items-center justify-between rounded-xl border border-slate-200/80 px-3.5 py-2.5 text-xs dark:border-slate-800"
                  >
                    <div>
                      <p className="font-mono font-semibold">{b.id}</p>
                      <p className="text-[11px] text-slate-500">
                        {formatBytes(b.size_bytes)} • {formatTimestamp(b.created_at)}
                      </p>
                    </div>
                    <Button
                      size="sm"
                      variant="outline"
                      onClick={() => setConfirmRestoreId(b.id)}
                    >
                      Restore
                    </Button>
                  </div>
                ))}
              </div>
            )}
          </div>
        </Card>

        <Card>
          <CardHeader
            title="Server Configuration"
            subtitle="Read-only runtime flags from /api/v1/admin/config"
          />
          <div className="p-4 text-xs">
            {!config ? (
              <p className="text-slate-500">Configuration endpoint unavailable.</p>
            ) : (
              <div className="grid grid-cols-2 gap-2.5">
                {[
                  ["Listen", `${config.host}:${config.port}`],
                  ["Node Role", config.node_role],
                  ["Buffer Capacity", `${config.buffer_pool_capacity} pages`],
                  ["Sync on Write", config.sync_on_write ? "Enabled" : "Disabled"],
                  ["Encrypt at Rest", config.encrypt_at_rest ? "AES-GCM" : "Off"],
                  ["Rate Limit", `${config.rate_limit_rps} req/s (burst ${config.rate_limit_burst})`],
                ].map(([label, val]) => (
                  <div
                    key={label}
                    className="rounded-xl border border-slate-200/80 p-2.5 dark:border-slate-800"
                  >
                    <p className="text-[10px] text-slate-500">{label}</p>
                    <p className="mt-0.5 font-mono font-medium">{val}</p>
                  </div>
                ))}
              </div>
            )}
          </div>
        </Card>
      </div>

      {/* QuickDB Cloud & Unsupported Features Disclosure */}
      <div className="grid gap-6 lg:grid-cols-2">
        <Card>
          <CardHeader
            title="Cloud Plans & Organizations"
            subtitle="Live SaaS tenancy endpoints (/api/v1/cloud/*)"
            action={<Cloud className="h-4 w-4 text-blue-500" />}
          />
          <div className="space-y-2 p-4 text-xs">
            {plans.length === 0 && orgs.length === 0 ? (
              <p className="text-slate-500">No cloud organizations registered yet.</p>
            ) : (
              <>
                <p className="font-semibold">Available Plans ({plans.length})</p>
                <div className="flex flex-wrap gap-2">
                  {plans.map((p) => (
                    <Badge key={p.id} tone="blue">
                      {p.name} ({p.max_databases} DBs)
                    </Badge>
                  ))}
                </div>
                <p className="pt-2 font-semibold">Organizations ({orgs.length})</p>
                {orgs.map((o) => (
                  <div
                    key={o.slug}
                    className="flex items-center justify-between rounded-xl border border-slate-200/80 px-3 py-2 dark:border-slate-800"
                  >
                    <span className="font-mono font-semibold">{o.slug}</span>
                    <Badge tone="neutral">{o.plan_id}</Badge>
                  </div>
                ))}
              </>
            )}
          </div>
        </Card>

        <Card>
          <CardHeader
            title="Roadmap / Backend Required"
            subtitle="Capabilities intentionally marked unavailable because no backend route exists yet"
          />
          <ul className="space-y-2.5 p-4 text-xs text-slate-600 dark:text-slate-400">
            <li className="flex items-center justify-between rounded-xl border border-slate-200/80 px-3 py-2 dark:border-slate-800">
              <span>Self-Service Password Reset / Email Recovery</span>
              <Badge tone="amber">Needs Backend</Badge>
            </li>
            <li className="flex items-center justify-between rounded-xl border border-slate-200/80 px-3 py-2 dark:border-slate-800">
              <span>Host OS CPU / Memory / Disk IOPS Telemetry</span>
              <Badge tone="amber">Needs Backend</Badge>
            </li>
            <li className="flex items-center justify-between rounded-xl border border-slate-200/80 px-3 py-2 dark:border-slate-800">
              <span>Inline User Registration (Non-Cloud Standard Login)</span>
              <Badge tone="cyan">Admin Provisions via /users</Badge>
            </li>
          </ul>
        </Card>
      </div>

      <ConfirmDialog
        open={confirmDeleteUser !== null}
        title="Remove User"
        description={`Delete RBAC user "${confirmDeleteUser}"? Existing tokens for this user will lose access.`}
        confirmLabel="Remove User"
        loading={deletingUser}
        onCancel={() => setConfirmDeleteUser(null)}
        onConfirm={() => void handleDeleteUser()}
      />

      <ConfirmDialog
        open={confirmRestoreId !== null}
        title="Restore Backup"
        description={`Restore database files from backup "${confirmRestoreId}"? Active in-memory tables will reload from this snapshot.`}
        confirmLabel="Restore Snapshot"
        loading={restoring}
        onCancel={() => setConfirmRestoreId(null)}
        onConfirm={() => void handleRestoreConfirmed()}
      />
    </div>
  );
}
