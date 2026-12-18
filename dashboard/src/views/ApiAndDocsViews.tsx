import React, { useCallback, useEffect, useState } from "react";
import {
  CheckCircle2,
  Code2,
  KeyRound,
  Link2,
  Plus,
  RefreshCw,
  Server,
  ShieldCheck,
  Trash2,
} from "lucide-react";
import type { QuickStudioClient } from "../api";
import { appConfig } from "../config";
import { useToast } from "../components/ui/ToastProvider";
import type {
  APIKeyItem,
  CreateAPIKeyResponse,
  HealthResponse,
  ReadinessResponse,
  ServerConfigResponse,
} from "../types";
import { formatTimestamp } from "../utils/format";
import {
  Badge,
  Button,
  Card,
  CardHeader,
  ConfirmDialog,
  CopyButton,
  EmptyState,
  ErrorBanner,
  Input,
  Select,
  Skeleton,
} from "../components/ui/Primitives";

interface ApiConnectionsViewProps {
  client: QuickStudioClient;
  selectedDatabase: string;
  health: HealthResponse | null;
  readiness: ReadinessResponse | null;
}

const API_ENDPOINTS_LIST = [
  { method: "GET", path: "/healthz", desc: "Server status, version, uptime, counts, buffer stats" },
  { method: "GET", path: "/readyz", desc: "Engine readiness probe" },
  { method: "GET|POST", path: "/api/v1/databases", desc: "List or create databases" },
  { method: "DELETE", path: "/api/v1/databases/{db}", desc: "Delete a database" },
  { method: "GET|POST", path: "/api/v1/databases/{db}/tables", desc: "List or create tables" },
  { method: "GET", path: "/api/v1/databases/{db}/tables/{table}/schema", desc: "Inspect SQL/KV table schema" },
  { method: "GET|POST", path: "/api/v1/databases/{db}/tables/{table}/records", desc: "List/search or insert records" },
  { method: "POST", path: "/api/v1/databases/{db}/query", desc: "Execute SQL with { sql, params }" },
  { method: "GET|POST", path: "/api/v1/api-keys", desc: "List or create API keys" },
];

export function ApiConnectionsView({
  client,
  selectedDatabase,
  health,
  readiness,
}: ApiConnectionsViewProps) {
  const toast = useToast();
  const [config, setConfig] = useState<ServerConfigResponse | null>(null);
  const [apiKeys, setApiKeys] = useState<APIKeyItem[]>([]);
  const [loadingKeys, setLoadingKeys] = useState(true);
  const [keysError, setKeysError] = useState("");

  // Create key form
  const [keyName, setKeyName] = useState("");
  const [keyRole, setKeyRole] = useState("admin");
  const [keyDbScope, setKeyDbScope] = useState("*");
  const [creatingKey, setCreatingKey] = useState(false);
  const [newlyCreatedKey, setNewlyCreatedKey] = useState<CreateAPIKeyResponse | null>(null);
  const [confirmRevokeId, setConfirmRevokeId] = useState<string | null>(null);
  const [revoking, setRevoking] = useState(false);

  // Live probe state
  const [probing, setProbing] = useState(false);
  const [probeLatencyMs, setProbeLatencyMs] = useState<number | null>(null);

  const loadData = useCallback(async () => {
    setLoadingKeys(true);
    setKeysError("");
    const [cfgRes, keysRes] = await Promise.allSettled([
      client.serverConfig(),
      client.listApiKeys(),
    ]);
    if (cfgRes.status === "fulfilled") {
      setConfig(cfgRes.value);
    }
    if (keysRes.status === "fulfilled") {
      setApiKeys(keysRes.value);
    } else {
      setKeysError(keysRes.reason instanceof Error ? keysRes.reason.message : "Unable to load API keys");
    }
    setLoadingKeys(false);
  }, [client]);

  useEffect(() => {
    void loadData();
  }, [loadData]);

  const handleTestConnection = async () => {
    if (probing) return;
    setProbing(true);
    const t0 = performance.now();
    try {
      await Promise.all([client.health(), client.readyz()]);
      const elapsed = performance.now() - t0;
      setProbeLatencyMs(elapsed);
      toast.success("Connection verified", `/healthz and /readyz responded in ${elapsed.toFixed(1)} ms`);
    } catch (err) {
      toast.error("Connection test failed", err instanceof Error ? err.message : "Backend unreachable");
    } finally {
      setProbing(false);
    }
  };

  const handleCreateKey = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!keyName.trim() || creatingKey) return;
    setCreatingKey(true);
    try {
      const allowed = keyDbScope
        .split(",")
        .map((s) => s.trim())
        .filter(Boolean);
      const created = await client.createApiKey(
        keyName.trim(),
        keyRole,
        allowed.length > 0 ? allowed : ["*"],
      );
      setNewlyCreatedKey(created);
      setKeyName("");
      toast.success("API key generated", "Copy and store the secret key now — it is shown once.");
      await loadData();
    } catch (err) {
      toast.error("Failed to create API key", err instanceof Error ? err.message : "Unknown error");
    } finally {
      setCreatingKey(false);
    }
  };

  const handleRevokeConfirmed = async () => {
    if (!confirmRevokeId || revoking) return;
    setRevoking(true);
    try {
      await client.revokeApiKey(confirmRevokeId);
      toast.success("API key revoked", `Revoked key ID ${confirmRevokeId}.`);
      setConfirmRevokeId(null);
      await loadData();
    } catch (err) {
      toast.error("Revoke failed", err instanceof Error ? err.message : "Unknown error");
    } finally {
      setRevoking(false);
    }
  };

  const dbName = selectedDatabase || "shop";
  const sampleKey = newlyCreatedKey?.key || "YOUR_API_KEY";
  const httpUrl = appConfig.displayHttpUrl;
  const pythonSnippet = `from quickdb import QuickClient

client = QuickClient(
    base_url="${httpUrl}",
    database="${dbName}",
    api_key="${sampleKey}"
)

client.create_database("${dbName}")
res = client.query("SELECT * FROM students LIMIT 10", database="${dbName}", params=[])
print(res)`;

  const isHealthy = health?.status === "ok";
  const isReady = readiness?.status === "ready" || readiness?.status === "ok" || isHealthy;

  return (
    <div className="space-y-6">
      {/* Connection Summary */}
      <div className="grid gap-4 md:grid-cols-3">
        <Card className="p-4">
          <div className="flex items-center justify-between">
            <span className="text-xs font-medium text-slate-500 dark:text-slate-400">
              HTTP REST API
            </span>
            <Link2 className="h-4 w-4 text-cyan-500" />
          </div>
          <p className="mt-2 font-mono text-sm font-semibold">{httpUrl}</p>
          <div className="mt-3 flex items-center justify-between">
            <span className="text-[11px] text-slate-500">Port: 7070 (default)</span>
            <CopyButton text={httpUrl} />
          </div>
        </Card>

        <Card className="p-4">
          <div className="flex items-center justify-between">
            <span className="text-xs font-medium text-slate-500 dark:text-slate-400">
              Binary Wire Protocol
            </span>
            <Server className="h-4 w-4 text-violet-500" />
          </div>
          <p className="mt-2 font-mono text-sm font-semibold">
            {appConfig.wireHost}:{appConfig.wirePort}
          </p>
          <div className="mt-3 flex items-center justify-between">
            <span className="text-[11px] text-slate-500">TCP wire port: {appConfig.wirePort}</span>
            <CopyButton text={`${appConfig.wireHost}:${appConfig.wirePort}`} />
          </div>
        </Card>

        <Card className="p-4">
          <div className="flex items-center justify-between">
            <span className="text-xs font-medium text-slate-500 dark:text-slate-400">
              Connection Health
            </span>
            <ShieldCheck className="h-4 w-4 text-emerald-500" />
          </div>
          <div className="mt-2 flex items-center gap-2">
            <Badge tone={isHealthy ? "emerald" : "rose"}>
              /healthz: {isHealthy ? "ok" : "down"}
            </Badge>
            <Badge tone={isReady ? "cyan" : "amber"}>
              /readyz: {isReady ? "ready" : "not ready"}
            </Badge>
          </div>
          <div className="mt-3 flex items-center justify-between">
            <span className="text-[11px] text-slate-500">
              {probeLatencyMs !== null
                ? `Last probe: ${probeLatencyMs.toFixed(1)} ms`
                : config
                  ? `TLS: ${config.tls_enabled ? "Enabled" : "Local HTTP"}`
                  : "Run live probe"}
            </span>
            <Button
              size="sm"
              variant="outline"
              loading={probing}
              onClick={handleTestConnection}
              icon={<RefreshCw className="h-3 w-3" />}
            >
              Test
            </Button>
          </div>
        </Card>
      </div>

      {/* Python SDK Quick Connect + API Endpoints */}
      <div className="grid gap-6 lg:grid-cols-12">
        <Card className="lg:col-span-6">
          <CardHeader
            title="Python SDK Connection Example"
            subtitle="Connect using the official sdk/python package over HTTP REST + X-API-Key"
            action={<CopyButton text={pythonSnippet} label="Copy Code" />}
          />
          <div className="p-4">
            <pre className="overflow-x-auto rounded-xl border border-slate-200 bg-slate-950 p-4 font-mono text-xs leading-6 text-slate-100 dark:border-slate-800">
              {pythonSnippet}
            </pre>
          </div>
        </Card>

        <Card className="lg:col-span-6">
          <CardHeader
            title="Available Backend Endpoints"
            subtitle="Verified REST routes implemented in the Go server"
          />
          <div className="max-h-[300px] divide-y divide-slate-200/70 overflow-y-auto px-4 py-2 dark:divide-slate-800">
            {API_ENDPOINTS_LIST.map((ep) => (
              <div key={ep.path} className="flex flex-wrap items-center justify-between gap-2 py-2.5 text-xs">
                <div className="flex items-center gap-2">
                  <Badge tone="blue">{ep.method}</Badge>
                  <code className="font-mono text-[11px] font-medium">{ep.path}</code>
                </div>
                <span className="text-[11px] text-slate-500 dark:text-slate-400">{ep.desc}</span>
              </div>
            ))}
          </div>
        </Card>
      </div>

      {/* API Keys Management */}
      <Card>
        <CardHeader
          title="API Keys"
          subtitle="Create and revoke X-API-Key tokens for applications and language SDKs"
        />
        <div className="space-y-4 p-4">
          {keysError && <ErrorBanner message={keysError} onRetry={() => void loadData()} />}

          {newlyCreatedKey && (
            <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-emerald-500/40 bg-emerald-500/10 p-4 text-xs">
              <div className="min-w-0">
                <div className="flex items-center gap-2 font-semibold text-emerald-700 dark:text-emerald-300">
                  <CheckCircle2 className="h-4 w-4" />
                  <span>New API Key Created ({newlyCreatedKey.name})</span>
                </div>
                <p className="mt-1 break-all font-mono text-[11px]">{newlyCreatedKey.key}</p>
              </div>
              <CopyButton text={newlyCreatedKey.key} label="Copy Secret" />
            </div>
          )}

          <form
            onSubmit={handleCreateKey}
            className="grid gap-3 rounded-xl border border-slate-200/80 bg-slate-50/70 p-3.5 dark:border-slate-800 dark:bg-[#090e18] md:grid-cols-12"
          >
            <div className="md:col-span-4">
              <Input
                placeholder="Key name (e.g. python-etl)"
                value={keyName}
                onChange={(e) => setKeyName(e.target.value)}
                required
              />
            </div>
            <div className="md:col-span-3">
              <Select value={keyRole} onChange={(e) => setKeyRole(e.target.value)}>
                <option value="admin">Role: admin</option>
                <option value="developer">Role: developer</option>
                <option value="readonly">Role: readonly</option>
              </Select>
            </div>
            <div className="md:col-span-3">
              <Input
                placeholder="Databases (* or db1,db2)"
                value={keyDbScope}
                onChange={(e) => setKeyDbScope(e.target.value)}
              />
            </div>
            <div className="md:col-span-2">
              <Button
                type="submit"
                variant="primary"
                loading={creatingKey}
                className="w-full"
                icon={<Plus className="h-3.5 w-3.5" />}
              >
                Create Key
              </Button>
            </div>
          </form>

          {loadingKeys ? (
            <Skeleton className="h-24 w-full" />
          ) : apiKeys.length === 0 ? (
            <EmptyState
              icon={<KeyRound className="h-5 w-5" />}
              title="No API keys yet"
              description="Generate an API key above to authenticate external SDKs using the X-API-Key header."
            />
          ) : (
            <div className="overflow-x-auto rounded-xl border border-slate-200/80 dark:border-slate-800">
              <table className="w-full text-left text-xs">
                <thead className="bg-slate-50 text-[11px] text-slate-500 dark:bg-[#090e18] dark:text-slate-400">
                  <tr>
                    <th className="px-3.5 py-2.5">Name</th>
                    <th className="px-3.5 py-2.5">Prefix</th>
                    <th className="px-3.5 py-2.5">Role</th>
                    <th className="px-3.5 py-2.5">Databases</th>
                    <th className="px-3.5 py-2.5">Created</th>
                    <th className="px-3.5 py-2.5 text-right">Action</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-200/70 dark:divide-slate-800">
                  {apiKeys.map((k) => (
                    <tr key={k.id}>
                      <td className="px-3.5 py-2.5 font-medium">{k.name}</td>
                      <td className="px-3.5 py-2.5 font-mono text-cyan-600 dark:text-cyan-400">
                        {k.prefix}...
                      </td>
                      <td className="px-3.5 py-2.5">
                        <Badge tone="violet">{k.role}</Badge>
                      </td>
                      <td className="px-3.5 py-2.5 font-mono text-[11px]">
                        {(k.allowed_databases ?? ["*"]).join(", ")}
                      </td>
                      <td className="px-3.5 py-2.5 text-[11px] text-slate-500">
                        {formatTimestamp(k.created_at)}
                      </td>
                      <td className="px-3.5 py-2.5 text-right">
                        {k.revoked ? (
                          <Badge tone="rose">Revoked</Badge>
                        ) : (
                          <Button
                            size="sm"
                            variant="danger"
                            onClick={() => setConfirmRevokeId(k.id)}
                            icon={<Trash2 className="h-3 w-3" />}
                          >
                            Revoke
                          </Button>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      </Card>

      <ConfirmDialog
        open={confirmRevokeId !== null}
        title="Revoke API Key"
        description="Any SDK clients or services using this API key will immediately receive 401 Unauthorized responses."
        confirmLabel="Revoke Key"
        loading={revoking}
        onCancel={() => setConfirmRevokeId(null)}
        onConfirm={() => void handleRevokeConfirmed()}
      />
    </div>
  );
}

const SDK_EXAMPLES: Record<string, { label: string; install: string; code: string }> = {
  python: {
    label: "Python",
    install: "pip install -e ./sdk/python",
    code: `from quickdb import QuickClient

db = QuickClient("${appConfig.displayHttpUrl}", database="shop", api_key="quickdb_live_...")
db.create_database("shop")
db.query("CREATE TABLE students (id INT PRIMARY KEY, name TEXT, age INT)")
db.query("INSERT INTO students VALUES ($1, $2, $3)", params=[1, "Aarav", 21])
rows = db.query("SELECT * FROM students")
print(rows)`,
  },
  node: {
    label: "Node.js / TS",
    install: "npm install ./sdk/nodejs",
    code: `import { QuickClient } from "quickdb";

const client = new QuickClient({
  baseUrl: "${appConfig.displayHttpUrl}",
  apiKey: "quickdb_live_...",
});

await client.createDatabase("shop");
const res = await client.query("shop", "SELECT * FROM students LIMIT 10", []);
console.log(res.rows);`,
  },
  go: {
    label: "Go",
    install: "import \"github.com/quickdb/quick-db/sdk/golang\"",
    code: `client := quickdb.New("${appConfig.displayHttpUrl}", quickdb.WithAPIKey("quickdb_live_..."))
res, err := client.Query(ctx, "shop", "SELECT * FROM students", nil)
if err != nil {
    log.Fatal(err)
}
fmt.Println(res.Rows)`,
  },
  java: {
    label: "Java",
    install: "Add sdk/java Maven/Gradle source",
    code: `QuickClient client = QuickClient.builder("${appConfig.displayHttpUrl}")
    .apiKey("quickdb_live_...")
    .build();
QueryResult result = client.query("shop", "SELECT * FROM students", List.of());
System.out.println(result.getRows());`,
  },
  csharp: {
    label: "C# / .NET",
    install: "dotnet add reference sdk/csharp",
    code: `using var client = new QuickClient("${appConfig.displayHttpUrl}", apiKey: "quickdb_live_...");
var result = await client.QueryAsync("shop", "SELECT * FROM students");
Console.WriteLine(result.RowsAffected);`,
  },
  php: {
    label: "PHP",
    install: "require 'sdk/php/src/QuickClient.php';",
    code: `$client = new QuickClient("${appConfig.displayHttpUrl}", "quickdb_live_...");
$result = $client->query("shop", "SELECT * FROM students", []);
print_r($result['rows']);`,
  },
};

export function SdkDocsView({ selectedDatabase }: { selectedDatabase: string }) {
  const [lang, setLang] = useState<string>("python");
  const active = SDK_EXAMPLES[lang];

  return (
    <div className="space-y-6">
      <Card>
        <CardHeader
          title="Multi-Language SDK Documentation"
          subtitle={`Official client examples targeting ${appConfig.displayHttpUrl} (DB: ${
            selectedDatabase || "shop"
          })`}
          action={<CopyButton text={active.code} label="Copy Example" />}
        />
        <div className="space-y-4 p-4">
          <div className="flex flex-wrap gap-2">
            {Object.entries(SDK_EXAMPLES).map(([key, item]) => (
              <Button
                key={key}
                size="sm"
                variant={lang === key ? "primary" : "outline"}
                onClick={() => setLang(key)}
                icon={<Code2 className="h-3.5 w-3.5" />}
              >
                {item.label}
              </Button>
            ))}
          </div>

          <div className="flex items-center justify-between rounded-xl border border-slate-200/80 bg-slate-50 px-3.5 py-2.5 text-xs dark:border-slate-800 dark:bg-[#090e18]">
            <div>
              <span className="text-slate-500">Install / Import: </span>
              <code className="font-mono font-semibold">{active.install}</code>
            </div>
            <CopyButton text={active.install} label="Copy" />
          </div>

          <pre className="overflow-x-auto rounded-xl border border-slate-200 bg-slate-950 p-4 font-mono text-xs leading-6 text-slate-100 dark:border-slate-800">
            {active.code}
          </pre>
        </div>
      </Card>

      <div className="grid gap-6 md:grid-cols-2">
        <Card className="p-5">
          <h3 className="text-sm font-semibold">Supported SQL Capabilities</h3>
          <ul className="mt-3 space-y-2 text-xs text-slate-600 dark:text-slate-400">
            <li>
              <code className="font-mono text-cyan-500">CREATE TABLE</code> with{" "}
              <code className="font-mono">INT, TEXT, FLOAT, BOOL</code>,{" "}
              <code className="font-mono">PRIMARY KEY, NOT NULL, UNIQUE, REFERENCES</code>
            </li>
            <li>
              <code className="font-mono text-cyan-500">INSERT INTO ... VALUES</code> with
              positional parameters <code className="font-mono">$1, $2</code> or{" "}
              <code className="font-mono">?</code>
            </li>
            <li>
              <code className="font-mono text-cyan-500">SELECT</code>,{" "}
              <code className="font-mono">WHERE</code>,{" "}
              <code className="font-mono">INNER JOIN / LEFT JOIN</code>,{" "}
              <code className="font-mono">ORDER BY</code>,{" "}
              <code className="font-mono">LIMIT / OFFSET</code>
            </li>
            <li>
              Aggregations: <code className="font-mono">COUNT, SUM, AVG, MIN, MAX</code> with{" "}
              <code className="font-mono">GROUP BY / HAVING</code>
            </li>
            <li>
              ACID Transactions via <code className="font-mono">/api/v1/transactions</code>
            </li>
          </ul>
        </Card>

        <Card className="p-5">
          <h3 className="text-sm font-semibold">HTTP Query Contract</h3>
          <p className="mt-2 text-xs text-slate-600 dark:text-slate-400">
            All REST clients and SDKs execute SQL using:
          </p>
          <pre className="mt-3 overflow-x-auto rounded-xl border border-slate-200 bg-slate-950 p-3.5 font-mono text-xs text-slate-100 dark:border-slate-800">
{`POST /api/v1/databases/${selectedDatabase || "shop"}/query
Content-Type: application/json
X-API-Key: <your-api-key>

{
  "sql": "SELECT * FROM students",
  "params": []
}`}
          </pre>
        </Card>
      </div>
    </div>
  );
}
