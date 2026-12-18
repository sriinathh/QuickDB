import React, { useCallback, useEffect, useMemo, useState } from "react";
import { Lock } from "lucide-react";
import { QuickStudioClient } from "./api";
import { Layout } from "./components/Layout";
import { Button, ErrorBanner, Input } from "./components/ui/Primitives";
import { useToast } from "./components/ui/ToastProvider";
import { appConfig } from "./config";
import type {
  AuthStatus,
  DatabaseInfo,
  HealthResponse,
  QueryHistoryEntry,
  ReadinessResponse,
  StudioPage,
  TelemetryStreamPayload,
} from "./types";
import { ApiConnectionsView, SdkDocsView } from "./views/ApiAndDocsViews";
import { DatabasesView, TablesView } from "./views/DatabasesAndTablesViews";
import { DataExplorerView } from "./views/DataExplorerView";
import { MonitoringView, SettingsView } from "./views/MonitoringAndSettingsViews";
import { OverviewView } from "./views/OverviewView";
import { QueryHistoryView, SqlWorkbenchView } from "./views/SqlWorkbenchView";

export function App() {
  const toast = useToast();
  const [page, setPage] = useState<StudioPage>("overview");
  const [theme, setTheme] = useState<"dark" | "light">(() =>
    localStorage.getItem("quickdb_theme") === "light" ? "light" : "dark",
  );
  const [token, setToken] = useState<string>(() => localStorage.getItem("quickdb_token") ?? "");
  const [currentUser, setCurrentUser] = useState<string>(() => localStorage.getItem("quickdb_user") ?? "");
  const [currentRole, setCurrentRole] = useState<string>(() => localStorage.getItem("quickdb_role") ?? "");
  const [authStatus, setAuthStatus] = useState<AuthStatus | null>(null);

  const [health, setHealth] = useState<HealthResponse | null>(null);
  const [readiness, setReadiness] = useState<ReadinessResponse | null>(null);
  const [healthError, setHealthError] = useState("");
  const [isLoadingGlobal, setIsLoadingGlobal] = useState(true);
  const [isRefreshing, setIsRefreshing] = useState(false);

  const [databases, setDatabases] = useState<DatabaseInfo[]>([]);
  const [selectedDatabase, setSelectedDatabase] = useState<string>("");
  const [selectedTable, setSelectedTable] = useState<string>("");
  const [sqlText, setSqlText] = useState<string>("SELECT * FROM students LIMIT 25;");
  const [recentQueries, setRecentQueries] = useState<QueryHistoryEntry[]>([]);

  // Auth modal state
  const [loginUser, setLoginUser] = useState("");
  const [loginPass, setLoginPass] = useState("");
  const [loginError, setLoginError] = useState("");
  const [signingIn, setSigningIn] = useState(false);

  const client = useMemo(
    () => new QuickStudioClient(appConfig.apiBaseUrl, token, ""),
    [token],
  );

  useEffect(() => {
    document.documentElement.classList.toggle("dark", theme === "dark");
    localStorage.setItem("quickdb_theme", theme);
  }, [theme]);

  const refreshGlobal = useCallback(async () => {
    setIsRefreshing(true);
    try {
      const [hRes, rRes, stRes] = await Promise.allSettled([
        client.health(),
        client.readyz(),
        client.authStatus(),
      ]);

      if (hRes.status === "fulfilled") {
        setHealth(hRes.value);
        setHealthError("");
      } else {
        setHealthError(
          hRes.reason instanceof Error ? hRes.reason.message : "Cannot reach QuickDB backend",
        );
      }

      if (rRes.status === "fulfilled") {
        setReadiness(rRes.value);
      } else {
        setReadiness(null);
      }

      if (stRes.status === "fulfilled") {
        const st = stRes.value;
        setAuthStatus(st);
        if (!st.auth_enabled || token) {
          const dbs = await client.listDatabases();
          setDatabases(dbs);
          setSelectedDatabase((prev) => {
            if (prev && dbs.some((d) => d.name === prev)) return prev;
            return dbs[0]?.name ?? "";
          });
        }
      }
    } catch (err) {
      setHealthError(err instanceof Error ? err.message : "Failed to refresh backend status");
    } finally {
      setIsLoadingGlobal(false);
      setIsRefreshing(false);
    }
  }, [client, token]);

  useEffect(() => {
    void refreshGlobal();
    const interval = window.setInterval(() => {
      void refreshGlobal();
    }, 10000);
    return () => window.clearInterval(interval);
  }, [refreshGlobal]);

  useEffect(() => {
    if (authStatus?.auth_enabled && !token) return;
    const es = new EventSource(client.streamUrl());
    es.addEventListener("telemetry", (ev) => {
      try {
        const payload = JSON.parse((ev as MessageEvent).data) as TelemetryStreamPayload;
        if (payload.health) {
          setHealth(payload.health);
          setHealthError("");
        }
        if (payload.recent_history && payload.recent_history.length > 0) {
          setRecentQueries(payload.recent_history);
        }
      } catch {
        // ignore malformed SSE event
      }
    });
    return () => {
      es.close();
    };
  }, [authStatus?.auth_enabled, client, token]);

  const handleAuthSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (signingIn) return;
    setSigningIn(true);
    setLoginError("");
    try {
      if (authStatus && !authStatus.has_users) {
        await client.bootstrapAdmin(loginUser.trim(), loginPass);
      }
      const res = await client.login(loginUser.trim(), loginPass);
      localStorage.setItem("quickdb_token", res.token);
      localStorage.setItem("quickdb_user", res.username);
      localStorage.setItem("quickdb_role", res.role);
      setToken(res.token);
      setCurrentUser(res.username);
      setCurrentRole(res.role);
      setLoginPass("");
      toast.success("Signed in", `Authenticated as ${res.username} (${res.role}).`);
    } catch (err) {
      setLoginError(err instanceof Error ? err.message : "Authentication failed");
    } finally {
      setSigningIn(false);
    }
  };

  const handleLogout = () => {
    localStorage.removeItem("quickdb_token");
    localStorage.removeItem("quickdb_user");
    localStorage.removeItem("quickdb_role");
    setToken("");
    setCurrentUser("");
    setCurrentRole("");
    setDatabases([]);
    toast.info("Signed out", "Session token cleared.");
  };

  if (authStatus?.auth_enabled && !token) {
    const isBootstrap = !authStatus.has_users;
    return (
      <div className="quickdb-studio-grid flex min-h-screen items-center justify-center p-4">
        <div className="w-full max-w-md space-y-5 rounded-2xl border border-slate-200 bg-white/95 p-6 shadow-2xl backdrop-blur-md dark:border-slate-800 dark:bg-[#0d1422]/95">
          <div className="flex items-center gap-3">
            <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-gradient-to-br from-cyan-400 via-blue-500 to-violet-600 font-bold text-white shadow-md">
              S
            </div>
            <div>
              <h1 className="text-base font-bold">QuickDB</h1>
              <p className="text-xs text-slate-500 dark:text-slate-400">
                {isBootstrap
                  ? "Create initial administrator account"
                  : "Sign in to access your database workspace"}
              </p>
            </div>
          </div>

          {loginError && <ErrorBanner message={loginError} />}

          <form onSubmit={handleAuthSubmit} className="space-y-3.5">
            <div>
              <label className="mb-1 block text-xs font-medium">Username</label>
              <Input
                value={loginUser}
                onChange={(e) => setLoginUser(e.target.value)}
                placeholder="admin"
                required
              />
            </div>
            <div>
              <label className="mb-1 block text-xs font-medium">Password</label>
              <Input
                type="password"
                value={loginPass}
                onChange={(e) => setLoginPass(e.target.value)}
                placeholder="Enter password"
                required
              />
            </div>
            <Button
              type="submit"
              variant="primary"
              size="lg"
              loading={signingIn}
              className="w-full"
              icon={<Lock className="h-4 w-4" />}
            >
              {isBootstrap ? "Create Admin & Sign In" : "Sign In"}
            </Button>
          </form>

          {!isBootstrap && (
            <p className="text-center text-[11px] text-slate-500 dark:text-slate-400">
              Self-service password reset is not implemented in the backend; contact an admin to
              manage accounts via <code className="font-mono">/api/v1/users</code>.
            </p>
          )}
        </div>
      </div>
    );
  }

  return (
    <Layout
      page={page}
      onNavigate={setPage}
      databases={databases}
      selectedDatabase={selectedDatabase}
      onSelectDatabase={(db) => {
        setSelectedDatabase(db);
        setSelectedTable("");
      }}
      health={health}
      readiness={readiness}
      isRefreshing={isRefreshing}
      onRefresh={() => void refreshGlobal()}
      theme={theme}
      onToggleTheme={() => setTheme((prev) => (prev === "dark" ? "light" : "dark"))}
      authSubject={authStatus?.auth_enabled ? currentUser : undefined}
      onLogout={authStatus?.auth_enabled ? handleLogout : undefined}
    >
      {healthError && (
        <div className="mb-5">
          <ErrorBanner
            message={`Backend connectivity issue (${appConfig.displayHttpUrl}): ${healthError}`}
            onRetry={() => void refreshGlobal()}
          />
        </div>
      )}

      {page === "overview" && (
        <OverviewView
          client={client}
          health={health}
          readiness={readiness}
          databases={databases}
          selectedDatabase={selectedDatabase}
          onSelectDatabase={setSelectedDatabase}
          onNavigate={setPage}
          recentQueries={recentQueries}
          isLoadingGlobal={isLoadingGlobal}
        />
      )}

      {page === "databases" && (
        <DatabasesView
          client={client}
          databases={databases}
          selectedDatabase={selectedDatabase}
          onSelectDatabase={(db) => {
            setSelectedDatabase(db);
            setSelectedTable("");
          }}
          onDatabasesChanged={refreshGlobal}
          onNavigate={setPage}
        />
      )}

      {page === "tables" && (
        <TablesView
          client={client}
          selectedDatabase={selectedDatabase}
          selectedTable={selectedTable}
          onSelectTable={setSelectedTable}
          onNavigate={setPage}
          onSchemaChanged={refreshGlobal}
        />
      )}

      {page === "data-explorer" && (
        <DataExplorerView
          client={client}
          selectedDatabase={selectedDatabase}
          selectedTable={selectedTable}
          onSelectTable={setSelectedTable}
          onNavigate={setPage}
          onRecordsChanged={refreshGlobal}
        />
      )}

      {page === "sql-editor" && (
        <SqlWorkbenchView
          client={client}
          databases={databases}
          selectedDatabase={selectedDatabase}
          onSelectDatabase={setSelectedDatabase}
          sqlText={sqlText}
          onChangeSqlText={setSqlText}
          onQueryExecuted={(entry) =>
            setRecentQueries((prev) => [entry, ...prev].slice(0, 25))
          }
          onSchemaChanged={refreshGlobal}
        />
      )}

      {page === "query-history" && (
        <QueryHistoryView
          client={client}
          localHistory={recentQueries}
          onLoadIntoEditor={(db, sql) => {
            if (db) setSelectedDatabase(db);
            setSqlText(sql);
          }}
          onNavigate={setPage}
        />
      )}

      {page === "connections" && (
        <ApiConnectionsView
          client={client}
          selectedDatabase={selectedDatabase}
          health={health}
          readiness={readiness}
        />
      )}

      {page === "docs" && <SdkDocsView selectedDatabase={selectedDatabase} />}

      {page === "monitoring" && (
        <MonitoringView client={client} health={health} readiness={readiness} />
      )}

      {page === "settings" && (
        <SettingsView
          client={client}
          theme={theme}
          onToggleTheme={() => setTheme((prev) => (prev === "dark" ? "light" : "dark"))}
          authStatus={authStatus}
          authSubject={currentUser}
          authRole={currentRole}
          onDatabasesChanged={refreshGlobal}
        />
      )}
    </Layout>
  );
}

export default App;
