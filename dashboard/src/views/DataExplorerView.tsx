import React, { useCallback, useEffect, useState } from "react";
import {
  ChevronLeft,
  ChevronRight,
  Database,
  Pencil,
  Plus,
  RefreshCw,
  Search,
  Sparkles,
  TableProperties,
  Trash2,
  X,
} from "lucide-react";
import type { QuickStudioClient } from "../api";
import { useToast } from "../components/ui/ToastProvider";
import type { RecordItem, StudioPage, TableInfo, TableSchema } from "../types";
import { formatTimestamp, stringifyCell } from "../utils/format";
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

interface DataExplorerViewProps {
  client: QuickStudioClient;
  selectedDatabase: string;
  selectedTable: string;
  onSelectTable: (table: string) => void;
  onNavigate: (page: StudioPage) => void;
  onRecordsChanged: () => Promise<void>;
}

const PAGE_SIZE = 25;

export function DataExplorerView({
  client,
  selectedDatabase,
  selectedTable,
  onSelectTable,
  onNavigate,
  onRecordsChanged,
}: DataExplorerViewProps) {
  const toast = useToast();
  const [tables, setTables] = useState<TableInfo[]>([]);
  const [schema, setSchema] = useState<TableSchema | null>(null);
  const [records, setRecords] = useState<RecordItem[]>([]);
  const [totalCount, setTotalCount] = useState(0);
  const [offset, setOffset] = useState(0);
  const [searchTerm, setSearchTerm] = useState("");
  const [appliedSearch, setAppliedSearch] = useState("");
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");

  // Insert state
  const [showInsert, setShowInsert] = useState(false);
  const [kvKey, setKvKey] = useState("");
  const [kvJson, setKvJson] = useState("{\n  \"name\": \"sample\"\n}");
  const [sqlFormValues, setSqlFormValues] = useState<Record<string, string>>({});
  const [submittingInsert, setSubmittingInsert] = useState(false);

  // Edit record state
  const [editingRecord, setEditingRecord] = useState<RecordItem | null>(null);
  const [editJson, setEditJson] = useState("");
  const [submittingEdit, setSubmittingEdit] = useState(false);

  // Delete / compact state
  const [confirmDeleteKey, setConfirmDeleteKey] = useState<string | null>(null);
  const [deleting, setDeleting] = useState(false);
  const [compacting, setCompacting] = useState(false);

  const loadTables = useCallback(async () => {
    if (!selectedDatabase) {
      setTables([]);
      return;
    }
    try {
      const list = await client.listTables(selectedDatabase);
      setTables(list);
      if (list.length > 0 && !list.some((t) => t.name === selectedTable)) {
        onSelectTable(list[0].name);
      }
    } catch {
      // handled in data fetch
    }
  }, [client, onSelectTable, selectedDatabase, selectedTable]);

  const loadData = useCallback(async () => {
    if (!selectedDatabase || !selectedTable) {
      setRecords([]);
      setSchema(null);
      setTotalCount(0);
      return;
    }
    setLoading(true);
    setError("");
    try {
      const [schemaRes, scanRes] = await Promise.all([
        client.getTableSchema(selectedDatabase, selectedTable),
        client.scanRecordsFiltered(selectedDatabase, selectedTable, appliedSearch, PAGE_SIZE, offset),
      ]);
      setSchema(schemaRes);
      setRecords(scanRes.records ?? []);
      setTotalCount(scanRes.total_count ?? scanRes.count ?? 0);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load records");
    } finally {
      setLoading(false);
    }
  }, [appliedSearch, client, offset, selectedDatabase, selectedTable]);

  useEffect(() => {
    void loadTables();
  }, [loadTables]);

  useEffect(() => {
    setOffset(0);
  }, [selectedDatabase, selectedTable]);

  useEffect(() => {
    void loadData();
  }, [loadData]);

  const parseSqlScalar = (raw: string, colType: string): unknown => {
    const t = colType.toUpperCase();
    if (t.includes("INT")) return Number.parseInt(raw, 10);
    if (t.includes("FLOAT") || t.includes("DOUBLE") || t.includes("REAL")) {
      return Number.parseFloat(raw);
    }
    if (t.includes("BOOL")) return raw === "true" || raw === "1";
    return raw;
  };

  const handleInsertSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!selectedDatabase || !selectedTable || submittingInsert) return;
    setSubmittingInsert(true);
    try {
      if (schema?.kind === "sql" && schema.columns.length > 0) {
        const cols: string[] = [];
        const vals: unknown[] = [];
        const placeholders: string[] = [];
        let paramIdx = 1;
        for (const col of schema.columns) {
          const raw = sqlFormValues[col.name];
          if (raw === undefined || raw === "") continue;
          cols.push(col.name);
          vals.push(parseSqlScalar(raw, col.type));
          placeholders.push(`$${paramIdx++}`);
        }
        if (cols.length === 0) {
          throw new Error("Provide at least one column value.");
        }
        await client.executeSQL(
          `INSERT INTO ${selectedTable} (${cols.join(", ")}) VALUES (${placeholders.join(", ")})`,
          selectedDatabase,
          vals,
        );
      } else {
        if (!kvKey.trim()) throw new Error("Record key is required.");
        const parsed = JSON.parse(kvJson);
        await client.insertRecord(selectedDatabase, selectedTable, kvKey.trim(), parsed);
      }
      toast.success("Record inserted", `Added record into ${selectedTable}.`);
      setSqlFormValues({});
      setKvKey("");
      setShowInsert(false);
      await loadData();
      await onRecordsChanged();
    } catch (err) {
      toast.error("Insert failed", err instanceof Error ? err.message : "Invalid input");
    } finally {
      setSubmittingInsert(false);
    }
  };

  const handleSaveEdit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!selectedDatabase || !selectedTable || !editingRecord || submittingEdit) return;
    setSubmittingEdit(true);
    try {
      const parsed = JSON.parse(editJson);
      await client.updateRecord(selectedDatabase, selectedTable, editingRecord.key, parsed);
      toast.success("Record updated", `Updated key "${editingRecord.key}".`);
      setEditingRecord(null);
      await loadData();
      await onRecordsChanged();
    } catch (err) {
      toast.error("Update failed", err instanceof Error ? err.message : "Invalid JSON value");
    } finally {
      setSubmittingEdit(false);
    }
  };

  const handleConfirmDelete = async () => {
    if (!selectedDatabase || !selectedTable || !confirmDeleteKey || deleting) return;
    setDeleting(true);
    try {
      await client.deleteRecord(selectedDatabase, selectedTable, confirmDeleteKey);
      toast.success("Record deleted", `Deleted key "${confirmDeleteKey}".`);
      setConfirmDeleteKey(null);
      await loadData();
      await onRecordsChanged();
    } catch (err) {
      toast.error("Delete failed", err instanceof Error ? err.message : "Unknown error");
    } finally {
      setDeleting(false);
    }
  };

  const handleCompact = async () => {
    if (!selectedDatabase || !selectedTable || compacting) return;
    setCompacting(true);
    try {
      await client.compactTable(selectedDatabase, selectedTable);
      toast.success("Table compacted", `Reclaimed stale records for ${selectedTable}.`);
      await loadData();
    } catch (err) {
      toast.error("Compact failed", err instanceof Error ? err.message : "Unknown error");
    } finally {
      setCompacting(false);
    }
  };

  if (!selectedDatabase) {
    return (
      <EmptyState
        icon={<Database className="h-5 w-5" />}
        title="No database selected"
        description="Choose a database first to inspect and edit table records."
        action={
          <Button variant="primary" onClick={() => onNavigate("databases")}>
            Select Database
          </Button>
        }
      />
    );
  }

  const sqlColumns = schema?.kind === "sql" ? schema.columns : [];
  const totalPages = Math.max(1, Math.ceil(totalCount / PAGE_SIZE));
  const currentPage = Math.floor(offset / PAGE_SIZE) + 1;

  return (
    <div className="space-y-5">
      <Card>
        <CardHeader
          title="Table Record Explorer"
          subtitle={`Browsing live rows in ${selectedDatabase}${selectedTable ? `.${selectedTable}` : ""}`}
          action={
            <div className="flex flex-wrap items-center gap-2">
              <div className="w-44">
                <Select
                  value={selectedTable}
                  onChange={(e) => onSelectTable(e.target.value)}
                >
                  {tables.length === 0 ? (
                    <option value="">No tables</option>
                  ) : (
                    tables.map((t) => (
                      <option key={t.name} value={t.name}>
                        {t.name} ({t.record_count})
                      </option>
                    ))
                  )}
                </Select>
              </div>
              <Button
                size="sm"
                variant="outline"
                loading={compacting}
                disabled={!selectedTable}
                onClick={handleCompact}
                icon={<Sparkles className="h-3.5 w-3.5" />}
              >
                Compact
              </Button>
              <Button
                size="sm"
                variant="primary"
                disabled={!selectedTable}
                onClick={() => setShowInsert((prev) => !prev)}
                icon={<Plus className="h-3.5 w-3.5" />}
              >
                Insert Row
              </Button>
            </div>
          }
        />

        <div className="space-y-4 p-4">
          {error && <ErrorBanner message={error} onRetry={() => void loadData()} />}

          {/* Search Bar */}
          <form
            onSubmit={(e) => {
              e.preventDefault();
              setOffset(0);
              setAppliedSearch(searchTerm.trim());
            }}
            className="flex flex-wrap items-center gap-2"
          >
            <div className="relative min-w-[220px] flex-1">
              <Search className="pointer-events-none absolute left-3 top-2.5 h-4 w-4 text-slate-400" />
              <Input
                className="pl-9"
                placeholder="Filter by key or text substring..."
                value={searchTerm}
                onChange={(e) => setSearchTerm(e.target.value)}
              />
            </div>
            <Button type="submit" variant="secondary">
              Filter
            </Button>
            {appliedSearch && (
              <Button
                variant="ghost"
                onClick={() => {
                  setSearchTerm("");
                  setAppliedSearch("");
                  setOffset(0);
                }}
              >
                Clear
              </Button>
            )}
            <Button
              variant="outline"
              onClick={() => void loadData()}
              icon={<RefreshCw className="h-3.5 w-3.5" />}
            >
              Reload
            </Button>
          </form>

          {/* Insert Form */}
          {showInsert && selectedTable && (
            <form
              onSubmit={handleInsertSubmit}
              className="space-y-3 rounded-xl border border-cyan-500/30 bg-cyan-500/5 p-4"
            >
              <div className="flex items-center justify-between">
                <h4 className="text-xs font-semibold">
                  Insert Record into <span className="font-mono">{selectedTable}</span>
                </h4>
                <button
                  type="button"
                  onClick={() => setShowInsert(false)}
                  className="text-slate-400 hover:text-slate-600"
                >
                  <X className="h-4 w-4" />
                </button>
              </div>

              {sqlColumns.length > 0 ? (
                <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
                  {sqlColumns.map((col) => (
                    <div key={col.name}>
                      <label className="mb-1 block text-[11px] font-medium">
                        <span className="font-mono">{col.name}</span>{" "}
                        <span className="text-slate-400">({col.type})</span>
                      </label>
                      <Input
                        placeholder={col.primary_key ? "Primary key value" : col.type}
                        value={sqlFormValues[col.name] ?? ""}
                        onChange={(e) =>
                          setSqlFormValues((prev) => ({ ...prev, [col.name]: e.target.value }))
                        }
                        required={col.primary_key || col.not_null}
                      />
                    </div>
                  ))}
                </div>
              ) : (
                <div className="space-y-3">
                  <div>
                    <label className="mb-1 block text-[11px] font-medium">Record Key</label>
                    <Input
                      placeholder="e.g. item_101"
                      value={kvKey}
                      onChange={(e) => setKvKey(e.target.value)}
                      required
                    />
                  </div>
                  <div>
                    <label className="mb-1 block text-[11px] font-medium">JSON Value</label>
                    <textarea
                      rows={4}
                      value={kvJson}
                      onChange={(e) => setKvJson(e.target.value)}
                      className="w-full rounded-lg border border-slate-300 bg-white p-2.5 font-mono text-xs dark:border-slate-700 dark:bg-[#090e18]"
                    />
                  </div>
                </div>
              )}

              <div className="flex justify-end gap-2">
                <Button variant="ghost" onClick={() => setShowInsert(false)}>
                  Cancel
                </Button>
                <Button type="submit" variant="primary" loading={submittingInsert}>
                  Save Record
                </Button>
              </div>
            </form>
          )}

          {/* Records Grid */}
          {!selectedTable ? (
            <EmptyState
              icon={<TableProperties className="h-5 w-5" />}
              title="No table selected"
              description="Create or choose a table in this database to view its records."
              action={
                <Button variant="primary" onClick={() => onNavigate("tables")}>
                  Manage Tables
                </Button>
              }
            />
          ) : loading ? (
            <div className="space-y-2">
              <Skeleton className="h-10 w-full" />
              <Skeleton className="h-10 w-full" />
              <Skeleton className="h-10 w-full" />
            </div>
          ) : records.length === 0 ? (
            <EmptyState
              icon={<TableProperties className="h-5 w-5" />}
              title="No matching records"
              description="Insert a row above or clear your search filter."
            />
          ) : (
            <div className="overflow-x-auto rounded-xl border border-slate-200/80 dark:border-slate-800">
              <table className="w-full text-left text-xs">
                <thead className="bg-slate-50 text-[11px] text-slate-500 dark:bg-[#090e18] dark:text-slate-400">
                  <tr>
                    <th className="px-3.5 py-2.5">Key</th>
                    {sqlColumns.length > 0 ? (
                      sqlColumns.map((col) => (
                        <th key={col.name} className="px-3.5 py-2.5 font-mono">
                          {col.name}
                        </th>
                      ))
                    ) : (
                      <th className="px-3.5 py-2.5">JSON Value</th>
                    )}
                    <th className="px-3.5 py-2.5">LSN</th>
                    <th className="px-3.5 py-2.5">Updated</th>
                    <th className="px-3.5 py-2.5 text-right">Actions</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-200/70 dark:divide-slate-800">
                  {records.map((rec) => {
                    const objVal =
                      rec.value && typeof rec.value === "object"
                        ? (rec.value as Record<string, unknown>)
                        : null;
                    return (
                      <tr
                        key={rec.key}
                        className="hover:bg-slate-50/70 dark:hover:bg-white/[0.02]"
                      >
                        <td className="px-3.5 py-2.5 font-mono font-semibold text-cyan-600 dark:text-cyan-400">
                          {rec.key}
                        </td>
                        {sqlColumns.length > 0 ? (
                          sqlColumns.map((col) => (
                            <td key={col.name} className="max-w-[220px] truncate px-3.5 py-2.5 font-mono">
                              {objVal ? stringifyCell(objVal[col.name]) : "—"}
                            </td>
                          ))
                        ) : (
                          <td className="max-w-md truncate px-3.5 py-2.5 font-mono">
                            {stringifyCell(rec.value)}
                          </td>
                        )}
                        <td className="px-3.5 py-2.5 font-mono text-slate-500">{rec.lsn}</td>
                        <td className="px-3.5 py-2.5 text-[11px] text-slate-500">
                          {formatTimestamp(rec.updated_at)}
                        </td>
                        <td className="px-3.5 py-2.5 text-right">
                          <div className="inline-flex items-center gap-1">
                            <Button
                              size="sm"
                              variant="ghost"
                              onClick={() => {
                                setEditingRecord(rec);
                                setEditJson(JSON.stringify(rec.value, null, 2));
                              }}
                              icon={<Pencil className="h-3.5 w-3.5" />}
                            />
                            <Button
                              size="sm"
                              variant="danger"
                              onClick={() => setConfirmDeleteKey(rec.key)}
                              icon={<Trash2 className="h-3.5 w-3.5" />}
                            />
                          </div>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}

          {/* Pagination */}
          {selectedTable && totalCount > 0 && (
            <div className="flex flex-wrap items-center justify-between gap-2 pt-1 text-xs text-slate-500 dark:text-slate-400">
              <span>
                Showing {offset + 1}–{Math.min(offset + records.length, totalCount)} of{" "}
                {totalCount.toLocaleString()} records
              </span>
              <div className="flex items-center gap-2">
                <Badge tone="neutral">
                  Page {currentPage} / {totalPages}
                </Badge>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={offset === 0}
                  onClick={() => setOffset((o) => Math.max(0, o - PAGE_SIZE))}
                  icon={<ChevronLeft className="h-3.5 w-3.5" />}
                >
                  Prev
                </Button>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={offset + PAGE_SIZE >= totalCount}
                  onClick={() => setOffset((o) => o + PAGE_SIZE)}
                  icon={<ChevronRight className="h-3.5 w-3.5" />}
                >
                  Next
                </Button>
              </div>
            </div>
          )}
        </div>
      </Card>

      {/* Edit Record Modal */}
      {editingRecord && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-slate-950/70 p-4 backdrop-blur-sm"
          role="dialog"
          aria-modal="true"
        >
          <form
            onSubmit={handleSaveEdit}
            className="w-full max-w-lg rounded-2xl border border-slate-200 bg-white p-5 shadow-2xl dark:border-slate-800 dark:bg-[#0d1422]"
          >
            <div className="flex items-center justify-between">
              <h3 className="text-sm font-semibold">
                Edit Record: <span className="font-mono text-cyan-500">{editingRecord.key}</span>
              </h3>
              <button
                type="button"
                onClick={() => setEditingRecord(null)}
                className="rounded-lg p-1 text-slate-400 hover:bg-slate-100 dark:hover:bg-white/5"
              >
                <X className="h-4 w-4" />
              </button>
            </div>
            <p className="mt-1 text-xs text-slate-500 dark:text-slate-400">
              Update the stored JSON document via PUT /records/{editingRecord.key}.
            </p>
            <textarea
              rows={8}
              value={editJson}
              onChange={(e) => setEditJson(e.target.value)}
              className="mt-3 w-full rounded-xl border border-slate-300 bg-slate-50 p-3 font-mono text-xs dark:border-slate-700 dark:bg-[#090e18]"
            />
            <div className="mt-4 flex justify-end gap-2">
              <Button variant="ghost" onClick={() => setEditingRecord(null)}>
                Cancel
              </Button>
              <Button type="submit" variant="primary" loading={submittingEdit}>
                Save Changes
              </Button>
            </div>
          </form>
        </div>
      )}

      <ConfirmDialog
        open={confirmDeleteKey !== null}
        title="Delete Record"
        description={`Permanently delete record key "${confirmDeleteKey}" from "${selectedTable}"?`}
        confirmLabel="Delete Record"
        loading={deleting}
        onCancel={() => setConfirmDeleteKey(null)}
        onConfirm={() => void handleConfirmDelete()}
      />
    </div>
  );
}
