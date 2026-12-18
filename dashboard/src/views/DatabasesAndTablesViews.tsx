import React, { useCallback, useEffect, useState } from "react";
import {
  ArrowRight,
  Database,
  Download,
  KeyRound,
  Layers,
  Plus,
  RefreshCw,
  Table2,
  Trash2,
} from "lucide-react";
import type { QuickStudioClient } from "../api";
import { useToast } from "../components/ui/ToastProvider";
import type {
  DatabaseInfo,
  DatabaseOverviewResponse,
  IndexInfo,
  StudioPage,
  TableInfo,
  TableSchema,
} from "../types";
import { formatTimestamp } from "../utils/format";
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

interface DatabasesViewProps {
  client: QuickStudioClient;
  databases: DatabaseInfo[];
  selectedDatabase: string;
  onSelectDatabase: (db: string) => void;
  onDatabasesChanged: () => Promise<void>;
  onNavigate: (page: StudioPage) => void;
}

export function DatabasesView({
  client,
  databases,
  selectedDatabase,
  onSelectDatabase,
  onDatabasesChanged,
  onNavigate,
}: DatabasesViewProps) {
  const toast = useToast();
  const [newDbName, setNewDbName] = useState("");
  const [creating, setCreating] = useState(false);
  const [exporting, setExporting] = useState(false);
  const [overview, setOverview] = useState<DatabaseOverviewResponse | null>(null);
  const [loadingOverview, setLoadingOverview] = useState(false);
  const [error, setError] = useState("");
  const [confirmDropDb, setConfirmDropDb] = useState<string | null>(null);
  const [dropping, setDropping] = useState(false);

  const loadOverview = useCallback(async () => {
    if (!selectedDatabase) {
      setOverview(null);
      return;
    }
    setLoadingOverview(true);
    setError("");
    try {
      const res = await client.databaseOverview(selectedDatabase);
      setOverview(res);
    } catch (err) {
      setOverview(null);
      setError(err instanceof Error ? err.message : "Failed to inspect database");
    } finally {
      setLoadingOverview(false);
    }
  }, [client, selectedDatabase]);

  useEffect(() => {
    void loadOverview();
  }, [loadOverview]);

  const handleCreateDatabase = async (e: React.FormEvent) => {
    e.preventDefault();
    const trimmed = newDbName.trim();
    if (!trimmed || creating) return;
    setCreating(true);
    try {
      await client.createDatabase(trimmed);
      toast.success("Database created", `Database "${trimmed}" is now ready.`);
      setNewDbName("");
      onSelectDatabase(trimmed);
      await onDatabasesChanged();
    } catch (err) {
      toast.error("Failed to create database", err instanceof Error ? err.message : "Unknown error");
    } finally {
      setCreating(false);
    }
  };

  const handleDropConfirmed = async () => {
    if (!confirmDropDb || dropping) return;
    setDropping(true);
    try {
      await client.dropDatabase(confirmDropDb);
      toast.success("Database deleted", `Dropped database "${confirmDropDb}".`);
      const target = confirmDropDb;
      setConfirmDropDb(null);
      if (selectedDatabase === target) {
        onSelectDatabase("");
      }
      await onDatabasesChanged();
    } catch (err) {
      toast.error("Delete database failed", err instanceof Error ? err.message : "Unknown error");
    } finally {
      setDropping(false);
    }
  };

  const handleExportSnapshot = async () => {
    if (!selectedDatabase || exporting) return;
    setExporting(true);
    try {
      const payload = await client.exportDatabase(selectedDatabase);
      const blob = new Blob([JSON.stringify(payload, null, 2)], { type: "application/json" });
      const url = URL.createObjectURL(blob);
      const link = document.createElement("a");
      link.href = url;
      link.download = `${selectedDatabase}-snapshot.json`;
      link.click();
      URL.revokeObjectURL(url);
      toast.success("Snapshot exported", `${selectedDatabase}-snapshot.json downloaded.`);
    } catch (err) {
      toast.error("Export failed", err instanceof Error ? err.message : "Unknown error");
    } finally {
      setExporting(false);
    }
  };

  return (
    <div className="space-y-6">
      <Card>
        <CardHeader
          title="Create New Database"
          subtitle="Provision a logical database namespace backed by QuickDB storage"
        />
        <form onSubmit={handleCreateDatabase} className="flex flex-col gap-3 p-5 sm:flex-row">
          <Input
            placeholder="e.g. analytics_prod"
            value={newDbName}
            onChange={(e) => setNewDbName(e.target.value)}
            required
          />
          <Button
            type="submit"
            variant="primary"
            loading={creating}
            icon={<Plus className="h-3.5 w-3.5" />}
            className="shrink-0"
          >
            Create Database
          </Button>
        </form>
      </Card>

      <div className="grid gap-6 lg:grid-cols-12">
        <Card className="lg:col-span-5">
          <CardHeader
            title={`Databases (${databases.length})`}
            subtitle="Select a database to inspect tables or drop it safely"
            action={
              <Button
                size="sm"
                variant="outline"
                onClick={() => void onDatabasesChanged()}
                icon={<RefreshCw className="h-3.5 w-3.5" />}
              >
                Refresh
              </Button>
            }
          />
          <div className="p-4">
            {databases.length === 0 ? (
              <EmptyState
                icon={<Database className="h-5 w-5" />}
                title="No databases yet"
                description="Use the form above to create your first QuickDB database."
              />
            ) : (
              <div className="space-y-2.5">
                {databases.map((db) => {
                  const active = db.name === selectedDatabase;
                  return (
                    <div
                      key={db.name}
                      className={`flex items-center justify-between gap-3 rounded-xl border p-3.5 transition ${
                        active
                          ? "border-cyan-500/50 bg-cyan-500/5 ring-1 ring-cyan-500/20"
                          : "border-slate-200/80 dark:border-slate-800"
                      }`}
                    >
                      <button
                        type="button"
                        onClick={() => onSelectDatabase(db.name)}
                        className="min-w-0 flex-1 text-left"
                      >
                        <div className="flex items-center gap-2">
                          <span className="truncate font-mono text-xs font-semibold">{db.name}</span>
                          {active && <Badge tone="cyan">Selected</Badge>}
                        </div>
                        <p className="mt-1 text-[11px] text-slate-500 dark:text-slate-400">
                          {db.tables} {db.tables === 1 ? "table" : "tables"}
                          {db.created_at ? ` • ${formatTimestamp(db.created_at)}` : ""}
                        </p>
                      </button>

                      <div className="flex items-center gap-1.5">
                        <Button
                          size="sm"
                          variant="outline"
                          onClick={() => {
                            onSelectDatabase(db.name);
                            onNavigate("tables");
                          }}
                          icon={<ArrowRight className="h-3.5 w-3.5" />}
                        >
                          Open
                        </Button>
                        <Button
                          size="sm"
                          variant="danger"
                          onClick={() => setConfirmDropDb(db.name)}
                          aria-label={`Delete ${db.name}`}
                          icon={<Trash2 className="h-3.5 w-3.5" />}
                        />
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        </Card>

        <Card className="lg:col-span-7">
          <CardHeader
            title={selectedDatabase ? `Database Details: ${selectedDatabase}` : "Database Details"}
            subtitle="Live tables, primary keys, foreign-key references, and indexes"
            action={
              selectedDatabase ? (
                <div className="flex gap-2">
                  <Button
                    size="sm"
                    variant="outline"
                    loading={exporting}
                    onClick={handleExportSnapshot}
                    icon={<Download className="h-3.5 w-3.5" />}
                  >
                    Export JSON
                  </Button>
                  <Button size="sm" variant="primary" onClick={() => onNavigate("tables")}>
                    Open Tables
                  </Button>
                </div>
              ) : undefined
            }
          />
          <div className="p-4">
            {error && <ErrorBanner message={error} onRetry={() => void loadOverview()} />}
            {!selectedDatabase ? (
              <EmptyState
                icon={<Layers className="h-5 w-5" />}
                title="Select a database"
                description="Choose a database on the left to view its tables and relational structure."
              />
            ) : loadingOverview ? (
              <div className="space-y-3">
                <Skeleton className="h-20 w-full" />
                <Skeleton className="h-20 w-full" />
              </div>
            ) : !overview || overview.tables.length === 0 ? (
              <EmptyState
                icon={<Table2 className="h-5 w-5" />}
                title={`"${selectedDatabase}" has no tables`}
                description="Navigate to Tables or run a CREATE TABLE statement in the SQL Editor."
                action={
                  <Button size="sm" variant="primary" onClick={() => onNavigate("tables")}>
                    Create Table
                  </Button>
                }
              />
            ) : (
              <div className="grid gap-3 sm:grid-cols-2">
                {overview.tables.map((tbl) => (
                  <div
                    key={tbl.name}
                    className="rounded-xl border border-slate-200/80 bg-slate-50/70 p-3.5 dark:border-slate-800 dark:bg-[#090e18]"
                  >
                    <div className="flex items-center justify-between gap-2">
                      <span className="truncate font-mono text-xs font-semibold">{tbl.name}</span>
                      <div className="flex items-center gap-1.5">
                        <Badge tone={tbl.kind === "sql" ? "blue" : "violet"}>
                          {tbl.kind.toUpperCase()}
                        </Badge>
                        <Badge tone="neutral">{tbl.record_count} rows</Badge>
                      </div>
                    </div>

                    {tbl.columns.length > 0 ? (
                      <div className="mt-2.5 space-y-1 border-t border-slate-200/70 pt-2 dark:border-slate-800">
                        {tbl.columns.map((col) => (
                          <div
                            key={col.name}
                            className="flex items-center justify-between text-[11px]"
                          >
                            <span className="flex items-center gap-1.5 font-mono text-slate-700 dark:text-slate-300">
                              {col.primary_key && <KeyRound className="h-3 w-3 text-amber-400" />}
                              {col.name}
                            </span>
                            <span className="font-mono text-slate-500">
                              {col.type}
                              {col.ref_table ? ` -> ${col.ref_table}.${col.ref_column}` : ""}
                            </span>
                          </div>
                        ))}
                      </div>
                    ) : (
                      <p className="mt-2 text-[11px] text-slate-500">
                        Schemaless key-value collection
                      </p>
                    )}

                    {tbl.indexes.length > 0 && (
                      <p className="mt-2 text-[10px] text-cyan-600 dark:text-cyan-400">
                        Indexes: {tbl.indexes.map((idx) => `${idx.name} (${idx.column})`).join(", ")}
                      </p>
                    )}
                  </div>
                ))}
              </div>
            )}
          </div>
        </Card>
      </div>

      <ConfirmDialog
        open={confirmDropDb !== null}
        title="Delete Database"
        description={`Are you sure you want to permanently delete "${confirmDropDb}" and all its tables and records? This action cannot be undone.`}
        confirmLabel="Delete Database"
        loading={dropping}
        onCancel={() => setConfirmDropDb(null)}
        onConfirm={() => void handleDropConfirmed()}
      />
    </div>
  );
}

interface TablesViewProps {
  client: QuickStudioClient;
  selectedDatabase: string;
  selectedTable: string;
  onSelectTable: (table: string) => void;
  onNavigate: (page: StudioPage) => void;
  onSchemaChanged: () => Promise<void>;
}

interface DesignerColumn {
  name: string;
  type: "INT" | "TEXT" | "FLOAT" | "BOOL";
  primary_key: boolean;
  not_null: boolean;
  unique: boolean;
}

export function TablesView({
  client,
  selectedDatabase,
  selectedTable,
  onSelectTable,
  onNavigate,
  onSchemaChanged,
}: TablesViewProps) {
  const toast = useToast();
  const [tables, setTables] = useState<TableInfo[]>([]);
  const [loadingTables, setLoadingTables] = useState(false);
  const [schema, setSchema] = useState<TableSchema | null>(null);
  const [indexes, setIndexes] = useState<IndexInfo[]>([]);
  const [loadingDetails, setLoadingDetails] = useState(false);
  const [error, setError] = useState("");

  // Create SQL/KV Table state
  const [tableMode, setTableMode] = useState<"sql" | "kv">("sql");
  const [newTableName, setNewTableName] = useState("");
  const [columns, setColumns] = useState<DesignerColumn[]>([
    { name: "id", type: "INT", primary_key: true, not_null: true, unique: true },
    { name: "name", type: "TEXT", primary_key: false, not_null: true, unique: false },
  ]);
  const [creatingTable, setCreatingTable] = useState(false);

  // Create Index state
  const [indexName, setIndexName] = useState("");
  const [indexColumn, setIndexColumn] = useState("");
  const [indexUnique, setIndexUnique] = useState(false);
  const [creatingIndex, setCreatingIndex] = useState(false);

  // Confirmations
  const [confirmDropTable, setConfirmDropTable] = useState<string | null>(null);
  const [droppingTable, setDroppingTable] = useState(false);
  const [confirmDropIndex, setConfirmDropIndex] = useState<string | null>(null);
  const [droppingIndex, setDroppingIndex] = useState(false);

  const loadTables = useCallback(async () => {
    if (!selectedDatabase) {
      setTables([]);
      return;
    }
    setLoadingTables(true);
    setError("");
    try {
      const list = await client.listTables(selectedDatabase);
      setTables(list);
      if (list.length > 0 && !list.some((t) => t.name === selectedTable)) {
        onSelectTable(list[0].name);
      } else if (list.length === 0) {
        onSelectTable("");
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load tables");
    } finally {
      setLoadingTables(false);
    }
  }, [client, onSelectTable, selectedDatabase, selectedTable]);

  const loadTableDetails = useCallback(async () => {
    if (!selectedDatabase || !selectedTable) {
      setSchema(null);
      setIndexes([]);
      return;
    }
    setLoadingDetails(true);
    const [schemaRes, idxRes] = await Promise.allSettled([
      client.getTableSchema(selectedDatabase, selectedTable),
      client.listIndexes(selectedDatabase, selectedTable),
    ]);
    if (schemaRes.status === "fulfilled") {
      setSchema(schemaRes.value);
    } else {
      setSchema(null);
    }
    if (idxRes.status === "fulfilled") {
      setIndexes(idxRes.value);
    } else {
      setIndexes([]);
    }
    setLoadingDetails(false);
  }, [client, selectedDatabase, selectedTable]);

  useEffect(() => {
    void loadTables();
  }, [loadTables]);

  useEffect(() => {
    void loadTableDetails();
  }, [loadTableDetails]);

  const handleCreateTable = async (e: React.FormEvent) => {
    e.preventDefault();
    const trimmed = newTableName.trim();
    if (!selectedDatabase || !trimmed || creatingTable) return;
    setCreatingTable(true);
    try {
      if (tableMode === "kv") {
        await client.createTable(selectedDatabase, trimmed);
      } else {
        const defs = columns
          .filter((c) => c.name.trim())
          .map((c) => {
            const parts = [c.name.trim(), c.type];
            if (c.primary_key) parts.push("PRIMARY KEY");
            if (c.not_null && !c.primary_key) parts.push("NOT NULL");
            if (c.unique && !c.primary_key) parts.push("UNIQUE");
            return parts.join(" ");
          });
        if (defs.length === 0) {
          throw new Error("Add at least one column.");
        }
        await client.executeSQL(
          `CREATE TABLE ${trimmed} (${defs.join(", ")})`,
          selectedDatabase,
        );
      }
      toast.success("Table created", `Created "${trimmed}" in ${selectedDatabase}.`);
      setNewTableName("");
      onSelectTable(trimmed);
      await loadTables();
      await onSchemaChanged();
    } catch (err) {
      toast.error("Create table failed", err instanceof Error ? err.message : "Unknown error");
    } finally {
      setCreatingTable(false);
    }
  };

  const handleDropTable = async () => {
    if (!selectedDatabase || !confirmDropTable || droppingTable) return;
    setDroppingTable(true);
    try {
      await client.dropTable(selectedDatabase, confirmDropTable);
      toast.success("Table dropped", `Removed "${confirmDropTable}".`);
      setConfirmDropTable(null);
      await loadTables();
      await onSchemaChanged();
    } catch (err) {
      toast.error("Drop table failed", err instanceof Error ? err.message : "Unknown error");
    } finally {
      setDroppingTable(false);
    }
  };

  const handleCreateIndex = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!selectedDatabase || !selectedTable || !indexName.trim() || !indexColumn.trim() || creatingIndex) {
      return;
    }
    setCreatingIndex(true);
    try {
      await client.createIndex(
        selectedDatabase,
        selectedTable,
        indexName.trim(),
        indexColumn.trim(),
        indexUnique,
      );
      toast.success("Index created", `B+ Tree index "${indexName.trim()}" built.`);
      setIndexName("");
      setIndexColumn("");
      setIndexUnique(false);
      await loadTableDetails();
    } catch (err) {
      toast.error("Create index failed", err instanceof Error ? err.message : "Unknown error");
    } finally {
      setCreatingIndex(false);
    }
  };

  const handleDropIndex = async () => {
    if (!selectedDatabase || !selectedTable || !confirmDropIndex || droppingIndex) return;
    setDroppingIndex(true);
    try {
      await client.dropIndex(selectedDatabase, selectedTable, confirmDropIndex);
      toast.success("Index dropped", `Removed index "${confirmDropIndex}".`);
      setConfirmDropIndex(null);
      await loadTableDetails();
    } catch (err) {
      toast.error("Drop index failed", err instanceof Error ? err.message : "Unknown error");
    } finally {
      setDroppingIndex(false);
    }
  };

  if (!selectedDatabase) {
    return (
      <EmptyState
        icon={<Database className="h-5 w-5" />}
        title="No database selected"
        description="Select or create a database first to inspect and design tables."
        action={
          <Button variant="primary" onClick={() => onNavigate("databases")}>
            Go to Databases
          </Button>
        }
      />
    );
  }

  return (
    <div className="space-y-6">
      {error && <ErrorBanner message={error} onRetry={() => void loadTables()} />}

      <div className="grid gap-6 lg:grid-cols-12">
        {/* Table List */}
        <Card className="lg:col-span-4">
          <CardHeader
            title={`Tables in ${selectedDatabase}`}
            subtitle={`${tables.length} tables`}
            action={
              <Button
                size="sm"
                variant="outline"
                onClick={() => void loadTables()}
                icon={<RefreshCw className="h-3.5 w-3.5" />}
              />
            }
          />
          <div className="p-4">
            {loadingTables ? (
              <div className="space-y-2.5">
                <Skeleton className="h-12 w-full" />
                <Skeleton className="h-12 w-full" />
              </div>
            ) : tables.length === 0 ? (
              <EmptyState
                icon={<Table2 className="h-5 w-5" />}
                title="No tables yet"
                description="Create a SQL schema table or Key-Value table using the builder."
              />
            ) : (
              <div className="space-y-2">
                {tables.map((t) => {
                  const active = t.name === selectedTable;
                  return (
                    <div
                      key={t.name}
                      className={`flex items-center justify-between gap-2 rounded-xl border p-3 transition ${
                        active
                          ? "border-cyan-500/50 bg-cyan-500/5 ring-1 ring-cyan-500/20"
                          : "border-slate-200/80 dark:border-slate-800"
                      }`}
                    >
                      <button
                        type="button"
                        onClick={() => onSelectTable(t.name)}
                        className="min-w-0 flex-1 text-left"
                      >
                        <p className="truncate font-mono text-xs font-semibold">{t.name}</p>
                        <p className="mt-0.5 text-[11px] text-slate-500 dark:text-slate-400">
                          {t.record_count.toLocaleString()} records
                        </p>
                      </button>
                      <div className="flex items-center gap-1">
                        <Button
                          size="sm"
                          variant="outline"
                          onClick={() => {
                            onSelectTable(t.name);
                            onNavigate("data-explorer");
                          }}
                        >
                          Rows
                        </Button>
                        <Button
                          size="sm"
                          variant="danger"
                          onClick={() => setConfirmDropTable(t.name)}
                          aria-label={`Drop ${t.name}`}
                          icon={<Trash2 className="h-3.5 w-3.5" />}
                        />
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        </Card>

        {/* Schema + Index Inspector */}
        <Card className="lg:col-span-8">
          <CardHeader
            title={selectedTable ? `Schema & Indexes: ${selectedTable}` : "Schema Inspector"}
            subtitle="Inspect columns, constraints, and manage B+ Tree indexes"
            action={
              selectedTable ? (
                <Button
                  size="sm"
                  variant="primary"
                  onClick={() => onNavigate("data-explorer")}
                  icon={<ArrowRight className="h-3.5 w-3.5" />}
                >
                  Open Data Explorer
                </Button>
              ) : undefined
            }
          />
          <div className="space-y-6 p-4">
            {!selectedTable ? (
              <EmptyState
                icon={<Table2 className="h-5 w-5" />}
                title="Select a table"
                description="Choose a table on the left to inspect its schema and secondary indexes."
              />
            ) : loadingDetails ? (
              <Skeleton className="h-36 w-full" />
            ) : (
              <>
                <div>
                  <div className="mb-2 flex items-center gap-2">
                    <span className="text-xs font-semibold">Columns</span>
                    <Badge tone={schema?.kind === "kv" ? "violet" : "blue"}>
                      {(schema?.kind ?? "sql").toUpperCase()} Table
                    </Badge>
                    {schema?.primary_key && (
                      <Badge tone="amber">PK: {schema.primary_key}</Badge>
                    )}
                  </div>

                  {schema && schema.columns.length > 0 ? (
                    <div className="overflow-x-auto rounded-xl border border-slate-200/80 dark:border-slate-800">
                      <table className="w-full text-left text-xs">
                        <thead className="bg-slate-50 text-[11px] text-slate-500 dark:bg-[#090e18] dark:text-slate-400">
                          <tr>
                            <th className="px-3.5 py-2.5">Column</th>
                            <th className="px-3.5 py-2.5">Type</th>
                            <th className="px-3.5 py-2.5">Constraints</th>
                          </tr>
                        </thead>
                        <tbody className="divide-y divide-slate-200/70 dark:divide-slate-800">
                          {schema.columns.map((col) => (
                            <tr key={col.name}>
                              <td className="px-3.5 py-2.5 font-mono font-medium">{col.name}</td>
                              <td className="px-3.5 py-2.5 font-mono text-cyan-600 dark:text-cyan-400">
                                {col.type}
                              </td>
                              <td className="px-3.5 py-2.5">
                                <div className="flex flex-wrap gap-1">
                                  {col.primary_key && <Badge tone="amber">PRIMARY KEY</Badge>}
                                  {col.not_null && <Badge tone="neutral">NOT NULL</Badge>}
                                  {col.unique && <Badge tone="violet">UNIQUE</Badge>}
                                  {col.ref_table && (
                                    <Badge tone="cyan">
                                      FK {"->"} {col.ref_table}.{col.ref_column}
                                    </Badge>
                                  )}
                                  {!col.primary_key && !col.not_null && !col.unique && !col.ref_table && (
                                    <span className="text-slate-400">—</span>
                                  )}
                                </div>
                              </td>
                            </tr>
                          ))}
                        </tbody>
                      </table>
                    </div>
                  ) : (
                    <p className="rounded-xl border border-slate-200/80 p-3 text-xs text-slate-500 dark:border-slate-800">
                      Schemaless Key-Value table: stores arbitrary JSON documents keyed by string.
                    </p>
                  )}
                </div>

                {/* B+ Tree Indexes */}
                <div className="space-y-3 border-t border-slate-200/80 pt-4 dark:border-slate-800">
                  <div className="flex items-center justify-between">
                    <span className="text-xs font-semibold">B+ Tree Secondary Indexes</span>
                    <Badge tone="neutral">{indexes.length}</Badge>
                  </div>

                  {indexes.length > 0 && (
                    <div className="grid gap-2 sm:grid-cols-2">
                      {indexes.map((idx) => (
                        <div
                          key={idx.name}
                          className="flex items-center justify-between rounded-xl border border-slate-200/80 px-3 py-2 text-xs dark:border-slate-800"
                        >
                          <div>
                            <p className="font-mono font-medium">{idx.name}</p>
                            <p className="text-[11px] text-slate-500">
                              Column: <span className="font-mono">{idx.column}</span>
                              {idx.unique ? " • UNIQUE" : ""}
                            </p>
                          </div>
                          {!idx.primary && (
                            <Button
                              size="sm"
                              variant="danger"
                              onClick={() => setConfirmDropIndex(idx.name)}
                              icon={<Trash2 className="h-3 w-3" />}
                            />
                          )}
                        </div>
                      ))}
                    </div>
                  )}

                  <form
                    onSubmit={handleCreateIndex}
                    className="grid gap-2 rounded-xl border border-slate-200/80 bg-slate-50/70 p-3 dark:border-slate-800 dark:bg-[#090e18] sm:grid-cols-4"
                  >
                    <Input
                      placeholder="Index name (idx_email)"
                      value={indexName}
                      onChange={(e) => setIndexName(e.target.value)}
                      required
                    />
                    <Input
                      placeholder="Column or JSON field"
                      value={indexColumn}
                      onChange={(e) => setIndexColumn(e.target.value)}
                      required
                    />
                    <label className="flex items-center gap-2 px-2 text-xs">
                      <input
                        type="checkbox"
                        checked={indexUnique}
                        onChange={(e) => setIndexUnique(e.target.checked)}
                        className="rounded border-slate-400"
                      />
                      Unique index
                    </label>
                    <Button type="submit" variant="secondary" loading={creatingIndex}>
                      Create Index
                    </Button>
                  </form>
                </div>
              </>
            )}
          </div>
        </Card>
      </div>

      {/* Create Table Designer */}
      <Card>
        <CardHeader
          title={`Create Table in ${selectedDatabase}`}
          subtitle="Design a typed SQL table via CREATE TABLE or a schemaless KV collection"
          action={
            <div className="flex rounded-lg border border-slate-200 p-0.5 dark:border-slate-800">
              <button
                type="button"
                onClick={() => setTableMode("sql")}
                className={`rounded-md px-3 py-1 text-xs font-medium transition ${
                  tableMode === "sql"
                    ? "bg-blue-600 text-white"
                    : "text-slate-500 hover:text-slate-900 dark:hover:text-white"
                }`}
              >
                SQL Table
              </button>
              <button
                type="button"
                onClick={() => setTableMode("kv")}
                className={`rounded-md px-3 py-1 text-xs font-medium transition ${
                  tableMode === "kv"
                    ? "bg-blue-600 text-white"
                    : "text-slate-500 hover:text-slate-900 dark:hover:text-white"
                }`}
              >
                KV Table
              </button>
            </div>
          }
        />

        <form onSubmit={handleCreateTable} className="space-y-4 p-5">
          <div className="max-w-sm">
            <label className="mb-1 block text-xs font-medium">Table Name</label>
            <Input
              placeholder="e.g. orders"
              value={newTableName}
              onChange={(e) => setNewTableName(e.target.value)}
              required
            />
          </div>

          {tableMode === "sql" && (
            <div className="space-y-2.5">
              <div className="flex items-center justify-between">
                <span className="text-xs font-medium">SQL Columns</span>
                <Button
                  size="sm"
                  variant="outline"
                  onClick={() =>
                    setColumns((prev) => [
                      ...prev,
                      {
                        name: "",
                        type: "TEXT",
                        primary_key: false,
                        not_null: false,
                        unique: false,
                      },
                    ])
                  }
                  icon={<Plus className="h-3.5 w-3.5" />}
                >
                  Add Column
                </Button>
              </div>
              {columns.map((col, idx) => (
                <div
                  key={idx}
                  className="grid gap-2 rounded-xl border border-slate-200/80 p-3 dark:border-slate-800 sm:grid-cols-12"
                >
                  <div className="sm:col-span-4">
                    <Input
                      placeholder="Column name"
                      value={col.name}
                      onChange={(e) =>
                        setColumns((prev) =>
                          prev.map((item, i) => (i === idx ? { ...item, name: e.target.value } : item)),
                        )
                      }
                      required
                    />
                  </div>
                  <div className="sm:col-span-3">
                    <Select
                      value={col.type}
                      onChange={(e) =>
                        setColumns((prev) =>
                          prev.map((item, i) =>
                            i === idx
                              ? { ...item, type: e.target.value as DesignerColumn["type"] }
                              : item,
                          ),
                        )
                      }
                    >
                      <option value="INT">INT</option>
                      <option value="TEXT">TEXT</option>
                      <option value="FLOAT">FLOAT</option>
                      <option value="BOOL">BOOL</option>
                    </Select>
                  </div>
                  <div className="flex flex-wrap items-center gap-3 text-xs sm:col-span-4">
                    <label className="flex items-center gap-1">
                      <input
                        type="checkbox"
                        checked={col.primary_key}
                        onChange={(e) =>
                          setColumns((prev) =>
                            prev.map((item, i) =>
                              i === idx ? { ...item, primary_key: e.target.checked } : item,
                            ),
                          )
                        }
                      />
                      PK
                    </label>
                    <label className="flex items-center gap-1">
                      <input
                        type="checkbox"
                        checked={col.not_null}
                        onChange={(e) =>
                          setColumns((prev) =>
                            prev.map((item, i) =>
                              i === idx ? { ...item, not_null: e.target.checked } : item,
                            ),
                          )
                        }
                      />
                      NOT NULL
                    </label>
                    <label className="flex items-center gap-1">
                      <input
                        type="checkbox"
                        checked={col.unique}
                        onChange={(e) =>
                          setColumns((prev) =>
                            prev.map((item, i) =>
                              i === idx ? { ...item, unique: e.target.checked } : item,
                            ),
                          )
                        }
                      />
                      UNIQUE
                    </label>
                  </div>
                  <div className="flex justify-end sm:col-span-1">
                    {columns.length > 1 && (
                      <Button
                        size="sm"
                        variant="ghost"
                        onClick={() =>
                          setColumns((prev) => prev.filter((_, i) => i !== idx))
                        }
                        icon={<Trash2 className="h-3.5 w-3.5 text-rose-500" />}
                      />
                    )}
                  </div>
                </div>
              ))}
            </div>
          )}

          <div className="flex justify-end">
            <Button type="submit" variant="primary" loading={creatingTable}>
              {tableMode === "sql" ? "Create SQL Table" : "Create KV Table"}
            </Button>
          </div>
        </form>
      </Card>

      <ConfirmDialog
        open={confirmDropTable !== null}
        title="Drop Table"
        description={`Permanently delete table "${confirmDropTable}" from "${selectedDatabase}"? All stored rows will be lost.`}
        confirmLabel="Drop Table"
        loading={droppingTable}
        onCancel={() => setConfirmDropTable(null)}
        onConfirm={() => void handleDropTable()}
      />

      <ConfirmDialog
        open={confirmDropIndex !== null}
        title="Drop Index"
        description={`Remove secondary index "${confirmDropIndex}" from table "${selectedTable}"?`}
        confirmLabel="Drop Index"
        loading={droppingIndex}
        onCancel={() => setConfirmDropIndex(null)}
        onConfirm={() => void handleDropIndex()}
      />
    </div>
  );
}
