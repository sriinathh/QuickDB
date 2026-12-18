import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  AlertCircle,
  BookmarkPlus,
  CheckCircle2,
  Database,
  Download,
  Eraser,
  History,
  Play,
  RefreshCw,
  RotateCcw,
  Search,
  Shield,
  Terminal,
  Trash2,
} from "lucide-react";
import type { QuickStudioClient } from "../api";
import { useToast } from "../components/ui/ToastProvider";
import type {
  DatabaseInfo,
  PreparedStatementItem,
  QueryHistoryEntry,
  SQLQueryResponse,
  StudioPage,
} from "../types";
import { formatTimestamp, stringifyCell } from "../utils/format";
import {
  Badge,
  Button,
  Card,
  CardHeader,
  CopyButton,
  EmptyState,
  ErrorBanner,
  Input,
  Select,
  Skeleton,
} from "../components/ui/Primitives";

const SQL_KEYWORDS = new Set([
  "SELECT",
  "FROM",
  "WHERE",
  "INSERT",
  "INTO",
  "VALUES",
  "UPDATE",
  "SET",
  "DELETE",
  "CREATE",
  "DROP",
  "TABLE",
  "INDEX",
  "ON",
  "JOIN",
  "INNER",
  "LEFT",
  "ORDER",
  "BY",
  "ASC",
  "DESC",
  "LIMIT",
  "OFFSET",
  "GROUP",
  "HAVING",
  "AND",
  "OR",
  "NOT",
  "NULL",
  "PRIMARY",
  "KEY",
  "UNIQUE",
  "REFERENCES",
  "BEGIN",
  "COMMIT",
  "ROLLBACK",
  "INT",
  "TEXT",
  "FLOAT",
  "BOOL",
  "AS",
  "DISTINCT",
  "COUNT",
  "SUM",
  "AVG",
  "MIN",
  "MAX",
]);

function highlightSqlTokens(line: string): React.ReactNode[] {
  const tokenRegex = /('(?:\\.|[^'])*'|--.*$|\b[A-Za-z_][A-Za-z0-9_]*\b|\$[0-9]+|\b[0-9]+(?:\.[0-9]+)?\b)/g;
  const parts: React.ReactNode[] = [];
  let lastIndex = 0;
  let match: RegExpExecArray | null;
  let keyIdx = 0;

  while ((match = tokenRegex.exec(line)) !== null) {
    if (match.index > lastIndex) {
      parts.push(line.slice(lastIndex, match.index));
    }
    const token = match[0];
    if (token.startsWith("--")) {
      parts.push(
        <span key={keyIdx++} className="italic text-slate-400 dark:text-slate-500">
          {token}
        </span>,
      );
    } else if (token.startsWith("'")) {
      parts.push(
        <span key={keyIdx++} className="text-emerald-600 dark:text-emerald-400">
          {token}
        </span>,
      );
    } else if (token.startsWith("$") || /^[0-9]/.test(token)) {
      parts.push(
        <span key={keyIdx++} className="text-amber-600 dark:text-amber-300">
          {token}
        </span>,
      );
    } else if (SQL_KEYWORDS.has(token.toUpperCase())) {
      parts.push(
        <span key={keyIdx++} className="font-semibold text-blue-600 dark:text-cyan-400">
          {token}
        </span>,
      );
    } else {
      parts.push(token);
    }
    lastIndex = tokenRegex.lastIndex;
  }

  if (lastIndex < line.length) {
    parts.push(line.slice(lastIndex));
  }
  return parts;
}

const SAMPLE_TEMPLATES = [
  {
    label: "Select Students",
    sql: "SELECT * FROM students LIMIT 25;",
  },
  {
    label: "Create Table",
    sql: "CREATE TABLE orders (id INT PRIMARY KEY, customer TEXT NOT NULL, total FLOAT);",
  },
  {
    label: "Parameterized Insert",
    sql: "INSERT INTO students (id, name, age) VALUES ($1, $2, $3);",
    params: '[101, "Aarav", 22]',
  },
  {
    label: "Aggregate Count",
    sql: "SELECT COUNT(*) AS total_rows FROM students;",
  },
];

interface SqlWorkbenchViewProps {
  client: QuickStudioClient;
  databases: DatabaseInfo[];
  selectedDatabase: string;
  onSelectDatabase: (db: string) => void;
  sqlText: string;
  onChangeSqlText: (sql: string) => void;
  onQueryExecuted: (entry: QueryHistoryEntry) => void;
  onSchemaChanged: () => Promise<void>;
}

export function SqlWorkbenchView({
  client,
  databases,
  selectedDatabase,
  onSelectDatabase,
  sqlText,
  onChangeSqlText,
  onQueryExecuted,
  onSchemaChanged,
}: SqlWorkbenchViewProps) {
  const toast = useToast();
  const [paramsText, setParamsText] = useState("[]");
  const [running, setRunning] = useState(false);
  const [result, setResult] = useState<SQLQueryResponse | null>(null);
  const [errorMsg, setErrorMsg] = useState("");
  const [activeTxnId, setActiveTxnId] = useState<number | null>(null);
  const [txnBusy, setTxnBusy] = useState(false);
  const [prepared, setPrepared] = useState<PreparedStatementItem[]>([]);
  const [preparing, setPreparing] = useState(false);
  const highlightRef = useRef<HTMLDivElement>(null);

  const loadPrepared = useCallback(async () => {
    try {
      const items = await client.listPrepared();
      setPrepared(items);
    } catch {
      // ignore if endpoint gated
    }
  }, [client]);

  useEffect(() => {
    void loadPrepared();
  }, [loadPrepared]);

  const parsedLines = useMemo(() => sqlText.split("\n"), [sqlText]);

  const parseParams = (): unknown[] => {
    const trimmed = paramsText.trim();
    if (!trimmed) return [];
    const parsed = JSON.parse(trimmed);
    if (!Array.isArray(parsed)) {
      throw new Error("Parameters must be a JSON array, e.g. [1, \"alice\"]");
    }
    return parsed;
  };

  const runQuery = useCallback(
    async (overrideSql?: string) => {
      const targetSql = (overrideSql ?? sqlText).trim();
      if (!targetSql || running) return;
      if (!selectedDatabase) {
        toast.error("Select a database", "Choose an active database before executing SQL.");
        return;
      }

      let params: unknown[] = [];
      try {
        params = parseParams();
      } catch (err) {
        setErrorMsg(err instanceof Error ? err.message : "Invalid parameters JSON");
        return;
      }

      setRunning(true);
      setErrorMsg("");
      try {
        const res = activeTxnId
          ? await client.executeTxnSQL(activeTxnId, targetSql, selectedDatabase, params)
          : await client.executeSQL(targetSql, selectedDatabase, params);
        setResult(res);
        onQueryExecuted({
          id: Date.now(),
          timestamp: new Date().toISOString(),
          actor: "studio",
          database: selectedDatabase,
          sql: targetSql,
          plan: res.plan,
          rows_affected: res.rows_affected ?? 0,
          duration_ms: res.duration_ms ?? 0,
          status: "ok",
        });

        const upper = targetSql.toUpperCase();
        if (upper.startsWith("CREATE ") || upper.startsWith("DROP ") || upper.startsWith("ALTER ")) {
          await onSchemaChanged();
        }
        toast.success("Query executed", `${res.rows_affected ?? 0} rows affected (${res.duration_ms?.toFixed(2) ?? 0} ms)`);
      } catch (err) {
        const message = err instanceof Error ? err.message : "Query execution failed";
        setErrorMsg(message);
        onQueryExecuted({
          id: Date.now(),
          timestamp: new Date().toISOString(),
          actor: "studio",
          database: selectedDatabase,
          sql: targetSql,
          rows_affected: 0,
          duration_ms: 0,
          status: "error",
          error: message,
        });
        toast.error("SQL error", message);
      } finally {
        setRunning(false);
      }
    },
    [activeTxnId, client, onQueryExecuted, onSchemaChanged, paramsText, running, selectedDatabase, sqlText, toast],
  );

  const handleEditorKeyDown = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
      e.preventDefault();
      void runQuery();
    }
  };

  const handleBeginTxn = async () => {
    if (txnBusy) return;
    setTxnBusy(true);
    try {
      const txn = await client.beginTransaction("SERIALIZABLE");
      setActiveTxnId(txn.transaction_id);
      toast.info("Transaction started", `TXN #${txn.transaction_id} (${txn.isolation_level})`);
    } catch (err) {
      toast.error("Begin transaction failed", err instanceof Error ? err.message : "Unknown error");
    } finally {
      setTxnBusy(false);
    }
  };

  const handleCommitTxn = async () => {
    if (!activeTxnId || txnBusy) return;
    setTxnBusy(true);
    try {
      await client.commitTransaction(activeTxnId);
      toast.success("Transaction committed", `TXN #${activeTxnId} committed cleanly.`);
      setActiveTxnId(null);
      await onSchemaChanged();
    } catch (err) {
      toast.error("Commit failed", err instanceof Error ? err.message : "Unknown error");
    } finally {
      setTxnBusy(false);
    }
  };

  const handleRollbackTxn = async () => {
    if (!activeTxnId || txnBusy) return;
    setTxnBusy(true);
    try {
      await client.rollbackTransaction(activeTxnId);
      toast.info("Transaction rolled back", `TXN #${activeTxnId} reverted.`);
      setActiveTxnId(null);
    } catch (err) {
      toast.error("Rollback failed", err instanceof Error ? err.message : "Unknown error");
    } finally {
      setTxnBusy(false);
    }
  };

  const handleSavePrepared = async () => {
    if (!sqlText.trim() || preparing) return;
    setPreparing(true);
    try {
      await client.prepareSQL(sqlText.trim(), selectedDatabase || undefined);
      toast.success("Prepared statement saved", "Cached on server for parameterized reuse.");
      await loadPrepared();
    } catch (err) {
      toast.error("Prepare failed", err instanceof Error ? err.message : "Unknown error");
    } finally {
      setPreparing(false);
    }
  };

  const handleExecutePrepared = async (item: PreparedStatementItem) => {
    if (running) return;
    let params: unknown[] = [];
    try {
      params = parseParams();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Invalid parameters JSON");
      return;
    }
    setRunning(true);
    setErrorMsg("");
    try {
      const res = await client.executePrepared(item.id, params);
      setResult(res);
      toast.success("Prepared statement executed", `${res.rows_affected ?? 0} rows affected.`);
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Prepared execution failed");
    } finally {
      setRunning(false);
    }
  };

  const exportCsv = () => {
    if (!result?.columns || !result.rows) return;
    const escapeCsv = (val: unknown) => {
      const str = stringifyCell(val);
      return /[",\n]/.test(str) ? `"${str.replace(/"/g, '""')}"` : str;
    };
    const lines = [
      result.columns.map(escapeCsv).join(","),
      ...result.rows.map((row) => row.map(escapeCsv).join(",")),
    ];
    const blob = new Blob([lines.join("\n")], { type: "text/csv;charset=utf-8;" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `${selectedDatabase || "quickdb"}-query-results.csv`;
    a.click();
    URL.revokeObjectURL(url);
  };

  return (
    <div className="space-y-6">
      {/* Toolbar & Editor */}
      <Card>
        <CardHeader
          title="SQL Query Workbench"
          subtitle="Executes against POST /api/v1/databases/{db}/query with { sql, params } • Press Ctrl/Cmd + Enter to run"
          action={
            <div className="flex flex-wrap items-center gap-2">
              {activeTxnId ? (
                <>
                  <Badge tone="amber">TXN #{activeTxnId}</Badge>
                  <Button size="sm" variant="primary" loading={txnBusy} onClick={handleCommitTxn}>
                    Commit
                  </Button>
                  <Button size="sm" variant="danger" loading={txnBusy} onClick={handleRollbackTxn}>
                    Rollback
                  </Button>
                </>
              ) : (
                <Button
                  size="sm"
                  variant="outline"
                  loading={txnBusy}
                  onClick={handleBeginTxn}
                  icon={<Shield className="h-3.5 w-3.5 text-amber-400" />}
                >
                  Begin TXN
                </Button>
              )}
            </div>
          }
        />

        <div className="space-y-4 p-4">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="flex flex-wrap items-center gap-2">
              <div className="w-48">
                <Select
                  aria-label="Target database"
                  value={selectedDatabase}
                  onChange={(e) => onSelectDatabase(e.target.value)}
                >
                  {databases.length === 0 ? (
                    <option value="">No databases</option>
                  ) : (
                    databases.map((db) => (
                      <option key={db.name} value={db.name}>
                        Database: {db.name}
                      </option>
                    ))
                  )}
                </Select>
              </div>
              {SAMPLE_TEMPLATES.map((tpl) => (
                <Button
                  key={tpl.label}
                  size="sm"
                  variant="ghost"
                  onClick={() => {
                    onChangeSqlText(tpl.sql);
                    if (tpl.params) setParamsText(tpl.params);
                  }}
                >
                  {tpl.label}
                </Button>
              ))}
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <CopyButton text={sqlText} label="Copy SQL" />
              <Button
                size="sm"
                variant="outline"
                onClick={() => {
                  onChangeSqlText("");
                  setResult(null);
                  setErrorMsg("");
                }}
                icon={<Eraser className="h-3.5 w-3.5" />}
              >
                Clear
              </Button>
              <Button
                size="sm"
                variant="outline"
                loading={preparing}
                onClick={handleSavePrepared}
                icon={<BookmarkPlus className="h-3.5 w-3.5" />}
              >
                Prepare
              </Button>
              <Button
                size="sm"
                variant="primary"
                loading={running}
                onClick={() => void runQuery()}
                icon={<Play className="h-3.5 w-3.5" />}
              >
                Run Query
              </Button>
            </div>
          </div>

          {/* Code Editor Surface with Line Numbers + Live Syntax Color Layer */}
          <div className="overflow-hidden rounded-xl border border-slate-300 bg-slate-50 dark:border-slate-700/90 dark:bg-[#070b14]">
            <div className="flex">
              <div
                aria-hidden="true"
                className="select-none border-r border-slate-200 bg-slate-100/80 px-3 py-3 text-right font-mono text-xs leading-6 text-slate-400 dark:border-slate-800 dark:bg-[#090e18] dark:text-slate-600"
              >
                {parsedLines.map((_, idx) => (
                  <div key={idx}>{idx + 1}</div>
                ))}
              </div>

              <div className="relative min-h-[210px] flex-1">
                <div
                  ref={highlightRef}
                  aria-hidden="true"
                  className="pointer-events-none absolute inset-0 overflow-hidden whitespace-pre-wrap break-words px-4 py-3 font-mono text-xs leading-6 text-slate-800 dark:text-slate-100"
                >
                  {parsedLines.map((line, idx) => (
                    <div key={idx}>{line ? highlightSqlTokens(line) : " "}</div>
                  ))}
                </div>
                <textarea
                  value={sqlText}
                  onChange={(e) => onChangeSqlText(e.target.value)}
                  onKeyDown={handleEditorKeyDown}
                  onScroll={(e) => {
                    if (highlightRef.current) {
                      highlightRef.current.scrollTop = e.currentTarget.scrollTop;
                    }
                  }}
                  spellCheck={false}
                  placeholder="SELECT * FROM students WHERE age >= $1;"
                  className="relative z-10 h-full min-h-[210px] w-full resize-y bg-transparent px-4 py-3 font-mono text-xs leading-6 text-transparent caret-cyan-500 focus:outline-none"
                />
              </div>
            </div>
          </div>

          <div className="grid gap-3 md:grid-cols-12">
            <div className="md:col-span-9">
              <label className="mb-1 block text-[11px] font-medium text-slate-500 dark:text-slate-400">
                Query Parameters JSON Array (bound to <code className="font-mono">$1, $2</code> or{" "}
                <code className="font-mono">?</code>)
              </label>
              <Input
                className="font-mono"
                value={paramsText}
                onChange={(e) => setParamsText(e.target.value)}
                placeholder='[] or [101, "Alice"]'
              />
            </div>
            <div className="flex items-end md:col-span-3">
              <div className="w-full rounded-xl border border-slate-200/80 px-3 py-2 text-[11px] text-slate-500 dark:border-slate-800 dark:text-slate-400">
                Payload: <code className="font-mono text-cyan-500">{"{ sql, params }"}</code>
              </div>
            </div>
          </div>

          {errorMsg && (
            <div className="flex items-start gap-2.5 rounded-xl border border-rose-500/40 bg-rose-500/10 p-3.5 text-xs text-rose-700 dark:text-rose-300">
              <AlertCircle className="mt-0.5 h-4 w-4 shrink-0" />
              <div className="min-w-0">
                <p className="font-semibold">Execution Error</p>
                <p className="mt-0.5 font-mono text-[11px] break-all">{errorMsg}</p>
              </div>
            </div>
          )}
        </div>
      </Card>

      {/* Results Panel */}
      <Card>
        <CardHeader
          title="Query Results"
          subtitle={
            result
              ? `Executed in ${result.duration_ms.toFixed(2)} ms • ${result.rows_affected} rows affected${
                  result.plan ? ` • Plan: ${result.plan}` : ""
                }`
              : "Run a SQL statement above to inspect tabular output"
          }
          action={
            result?.columns && result.rows ? (
              <Button
                size="sm"
                variant="outline"
                onClick={exportCsv}
                icon={<Download className="h-3.5 w-3.5" />}
              >
                Export CSV
              </Button>
            ) : undefined
          }
        />
        <div className="p-4">
          {running ? (
            <div className="space-y-2">
              <Skeleton className="h-9 w-full" />
              <Skeleton className="h-9 w-full" />
            </div>
          ) : !result ? (
            <EmptyState
              icon={<Terminal className="h-5 w-5" />}
              title="No query result yet"
              description="Write a SELECT, INSERT, UPDATE, DELETE, or CREATE TABLE query above and run it."
            />
          ) : result.columns && result.columns.length > 0 ? (
            <div className="overflow-x-auto rounded-xl border border-slate-200/80 dark:border-slate-800">
              <table className="w-full text-left text-xs">
                <thead className="bg-slate-50 text-[11px] text-slate-500 dark:bg-[#090e18] dark:text-slate-400">
                  <tr>
                    {result.columns.map((col) => (
                      <th key={col} className="px-3.5 py-2.5 font-mono font-semibold">
                        {col}
                      </th>
                    ))}
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-200/70 dark:divide-slate-800">
                  {(result.rows ?? []).length === 0 ? (
                    <tr>
                      <td
                        colSpan={result.columns.length}
                        className="px-3.5 py-6 text-center text-slate-500"
                      >
                        Query returned 0 rows.
                      </td>
                    </tr>
                  ) : (
                    (result.rows ?? []).map((row, rIdx) => (
                      <tr key={rIdx} className="hover:bg-slate-50/70 dark:hover:bg-white/[0.02]">
                        {row.map((cell, cIdx) => (
                          <td key={cIdx} className="max-w-xs truncate px-3.5 py-2.5 font-mono">
                            {stringifyCell(cell)}
                          </td>
                        ))}
                      </tr>
                    ))
                  )}
                </tbody>
              </table>
            </div>
          ) : (
            <div className="flex items-center gap-2.5 rounded-xl border border-emerald-500/35 bg-emerald-500/10 p-4 text-xs text-emerald-700 dark:text-emerald-300">
              <CheckCircle2 className="h-4 w-4 shrink-0" />
              <span>{result.message || `Statement completed (${result.rows_affected} rows affected).`}</span>
            </div>
          )}
        </div>
      </Card>

      {/* Prepared Statements */}
      {prepared.length > 0 && (
        <Card>
          <CardHeader
            title={`Prepared Statements (${prepared.length})`}
            subtitle="Saved server-side prepared statements"
          />
          <div className="divide-y divide-slate-200/70 p-4 dark:divide-slate-800">
            {prepared.map((item) => (
              <div
                key={item.id}
                className="flex flex-wrap items-center justify-between gap-3 py-2.5 first:pt-0 last:pb-0"
              >
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-2">
                    <Badge tone="violet">{item.id}</Badge>
                    {item.database && <Badge tone="neutral">{item.database}</Badge>}
                  </div>
                  <p className="mt-1 truncate font-mono text-xs">{item.sql}</p>
                </div>
                <div className="flex items-center gap-1.5">
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={() => void handleExecutePrepared(item)}
                    icon={<Play className="h-3 w-3" />}
                  >
                    Execute
                  </Button>
                  <Button
                    size="sm"
                    variant="danger"
                    onClick={async () => {
                      await client.closePrepared(item.id);
                      await loadPrepared();
                    }}
                    icon={<Trash2 className="h-3 w-3" />}
                  />
                </div>
              </div>
            ))}
          </div>
        </Card>
      )}
    </div>
  );
}

interface QueryHistoryViewProps {
  client: QuickStudioClient;
  localHistory: QueryHistoryEntry[];
  onLoadIntoEditor: (db: string, sql: string) => void;
  onNavigate: (page: StudioPage) => void;
}

export function QueryHistoryView({
  client,
  localHistory,
  onLoadIntoEditor,
  onNavigate,
}: QueryHistoryViewProps) {
  const [serverHistory, setServerHistory] = useState<QueryHistoryEntry[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [search, setSearch] = useState("");
  const [statusFilter, setStatusFilter] = useState<"all" | "ok" | "error">("all");

  const loadHistory = useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      const items = await client.queryHistory();
      setServerHistory(items);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load query history");
    } finally {
      setLoading(false);
    }
  }, [client]);

  useEffect(() => {
    void loadHistory();
  }, [loadHistory]);

  const combined = useMemo(() => {
    const base = serverHistory.length > 0 ? serverHistory : localHistory;
    return base.filter((entry) => {
      if (statusFilter !== "all" && entry.status !== statusFilter) return false;
      if (search.trim()) {
        const q = search.trim().toLowerCase();
        return (
          entry.sql.toLowerCase().includes(q) ||
          (entry.database ?? "").toLowerCase().includes(q)
        );
      }
      return true;
    });
  }, [localHistory, search, serverHistory, statusFilter]);

  return (
    <Card>
      <CardHeader
        title="Query History"
        subtitle="Audit trail of SQL statements executed via /api/v1/query/history"
        action={
          <Button
            size="sm"
            variant="outline"
            onClick={() => void loadHistory()}
            icon={<RefreshCw className="h-3.5 w-3.5" />}
          >
            Refresh
          </Button>
        }
      />

      <div className="space-y-4 p-4">
        {error && <ErrorBanner message={error} onRetry={() => void loadHistory()} />}

        <div className="flex flex-wrap items-center gap-2">
          <div className="relative min-w-[220px] flex-1">
            <Search className="pointer-events-none absolute left-3 top-2.5 h-4 w-4 text-slate-400" />
            <Input
              className="pl-9"
              placeholder="Search SQL or database..."
              value={search}
              onChange={(e) => setSearch(e.target.value)}
            />
          </div>
          <div className="w-36">
            <Select
              value={statusFilter}
              onChange={(e) => setStatusFilter(e.target.value as "all" | "ok" | "error")}
            >
              <option value="all">All statuses</option>
              <option value="ok">Succeeded</option>
              <option value="error">Errors</option>
            </Select>
          </div>
        </div>

        {loading && combined.length === 0 ? (
          <div className="space-y-2">
            <Skeleton className="h-12 w-full" />
            <Skeleton className="h-12 w-full" />
          </div>
        ) : combined.length === 0 ? (
          <EmptyState
            icon={<History className="h-5 w-5" />}
            title="No query history matching filter"
            description="Execute queries in the SQL Workbench to inspect latency, plans, and errors here."
            action={
              <Button variant="primary" onClick={() => onNavigate("sql-editor")}>
                Open SQL Editor
              </Button>
            }
          />
        ) : (
          <div className="overflow-x-auto rounded-xl border border-slate-200/80 dark:border-slate-800">
            <table className="w-full text-left text-xs">
              <thead className="bg-slate-50 text-[11px] text-slate-500 dark:bg-[#090e18] dark:text-slate-400">
                <tr>
                  <th className="px-3.5 py-2.5">Status</th>
                  <th className="px-3.5 py-2.5">Database</th>
                  <th className="px-3.5 py-2.5">SQL</th>
                  <th className="px-3.5 py-2.5">Duration</th>
                  <th className="px-3.5 py-2.5">Time</th>
                  <th className="px-3.5 py-2.5 text-right">Action</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-200/70 dark:divide-slate-800">
                {combined.map((entry) => (
                  <tr key={entry.id} className="hover:bg-slate-50/70 dark:hover:bg-white/[0.02]">
                    <td className="px-3.5 py-2.5">
                      <Badge tone={entry.status === "ok" ? "emerald" : "rose"}>
                        {entry.status}
                      </Badge>
                    </td>
                    <td className="px-3.5 py-2.5 font-mono">
                      <span className="inline-flex items-center gap-1">
                        <Database className="h-3 w-3 text-slate-400" />
                        {entry.database || "default"}
                      </span>
                    </td>
                    <td className="max-w-md px-3.5 py-2.5">
                      <p className="truncate font-mono">{entry.sql}</p>
                      {entry.error && (
                        <p className="mt-0.5 truncate text-[11px] text-rose-500">{entry.error}</p>
                      )}
                    </td>
                    <td className="px-3.5 py-2.5 font-mono text-slate-500">
                      {entry.duration_ms.toFixed(2)} ms
                    </td>
                    <td className="px-3.5 py-2.5 text-[11px] text-slate-500">
                      {formatTimestamp(entry.timestamp)}
                    </td>
                    <td className="px-3.5 py-2.5 text-right">
                      <Button
                        size="sm"
                        variant="outline"
                        onClick={() => {
                          onLoadIntoEditor(entry.database, entry.sql);
                          onNavigate("sql-editor");
                        }}
                        icon={<RotateCcw className="h-3 w-3" />}
                      >
                        Reopen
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
  );
}
