import type {
  APIKeyItem,
  AuditEventItem,
  AuthStatus,
  BackupItem,
  CloudInvoice,
  CloudOrganization,
  CloudOrgUsage,
  CloudPlan,
  CreateAPIKeyResponse,
  DatabaseInfo,
  DatabaseOverviewResponse,
  HealthResponse,
  IndexInfo,
  IntegrityResponse,
  LoginResponse,
  MonitoringResponse,
  PreparedStatementItem,
  QueryHistoryEntry,
  ReadinessResponse,
  RecordItem,
  RecordScanResult,
  ReplicationPromoteResponse,
  ReplicationStatusResponse,
  ServerConfigResponse,
  SQLQueryResponse,
  StorageUsageResponse,
  TableInfo,
  TableSchema,
  TransactionItem,
  UserItem,
} from "./types";

export class StudioApiError extends Error {
  readonly status: number;
  readonly code: string;

  constructor(status: number, code: string, message: string) {
    super(message);
    this.status = status;
    this.code = code;
  }
}

export class QuickStudioClient {
  private baseUrl: string;
  private token: string;
  private apiKey: string;

  constructor(baseUrl = "", token = "", apiKey = "") {
    this.baseUrl = baseUrl.replace(/\/+$/, "");
    this.token = token;
    this.apiKey = apiKey;
  }

  setCredentials(baseUrl: string, token: string, apiKey: string) {
    this.baseUrl = baseUrl.replace(/\/+$/, "");
    this.token = token;
    this.apiKey = apiKey;
  }

  private async request<T>(method: string, path: string, body?: unknown): Promise<T> {
    const headers: Record<string, string> = {};
    if (body !== undefined) {
      headers["Content-Type"] = "application/json";
    }
    if (this.apiKey) {
      headers["X-API-Key"] = this.apiKey;
    } else if (this.token) {
      headers["Authorization"] = `Bearer ${this.token}`;
    }

    const resp = await fetch(`${this.baseUrl}${path}`, {
      method,
      headers,
      body: body !== undefined ? JSON.stringify(body) : undefined,
    });

    const text = await resp.text();
    if (!resp.ok) {
      let code = "";
      let message = text || resp.statusText;
      try {
        const parsed = JSON.parse(text) as { error?: { code?: string; message?: string } };
        if (parsed?.error?.message) {
          code = parsed.error.code ?? "";
          message = parsed.error.message;
        }
      } catch {
        // leave raw text
      }
      throw new StudioApiError(resp.status, code, message);
    }

    if (!text.trim()) {
      return undefined as T;
    }
    return JSON.parse(text) as T;
  }

  health() {
    return this.request<HealthResponse>("GET", "/healthz");
  }

  readyz() {
    return this.request<ReadinessResponse>("GET", "/readyz");
  }

  authStatus() {
    return this.request<AuthStatus>("GET", "/api/v1/auth/status");
  }

  bootstrapAdmin(username: string, password: string) {
    return this.request<UserItem>("POST", "/api/v1/auth/bootstrap", { username, password });
  }

  login(username: string, password: string) {
    return this.request<LoginResponse>("POST", "/api/v1/auth/login", { username, password });
  }

  me() {
    return this.request<{ subject: string; role: string; allowed_databases: string[] }>("GET", "/api/v1/auth/me");
  }

  async listDatabases() {
    const res = await this.request<{ databases: DatabaseInfo[] }>("GET", "/api/v1/databases");
    return res.databases ?? [];
  }

  createDatabase(name: string) {
    return this.request<DatabaseInfo>("POST", "/api/v1/databases", { name });
  }

  dropDatabase(name: string) {
    return this.request("DELETE", `/api/v1/databases/${encodeURIComponent(name)}`);
  }

  databaseOverview(db: string) {
    return this.request<DatabaseOverviewResponse>("GET", `/api/v1/databases/${encodeURIComponent(db)}/overview`);
  }

  exportDatabase(db: string) {
    return this.request<Record<string, unknown>>("GET", `/api/v1/databases/${encodeURIComponent(db)}/export`);
  }

  async listTables(db: string) {
    const res = await this.request<{ tables: TableInfo[] }>("GET", `/api/v1/databases/${encodeURIComponent(db)}/tables`);
    return res.tables ?? [];
  }

  createTable(db: string, name: string) {
    return this.request<TableInfo>("POST", `/api/v1/databases/${encodeURIComponent(db)}/tables`, { name });
  }

  dropTable(db: string, table: string) {
    return this.request("DELETE", `/api/v1/databases/${encodeURIComponent(db)}/tables/${encodeURIComponent(table)}`);
  }

  getTableSchema(db: string, table: string) {
    return this.request<TableSchema>("GET", `/api/v1/databases/${encodeURIComponent(db)}/tables/${encodeURIComponent(table)}/schema`);
  }

  async scanRecords(db: string, table: string) {
    const res = await this.scanRecordsFiltered(db, table);
    return res.records ?? [];
  }

  scanRecordsFiltered(db: string, table: string, q?: string, limit = 100, offset = 0) {
    const qs = new URLSearchParams();
    if (q && q.trim()) qs.set("q", q.trim());
    if (limit > 0) qs.set("limit", String(limit));
    if (offset > 0) qs.set("offset", String(offset));
    const suffix = qs.toString() ? `?${qs.toString()}` : "";
    return this.request<RecordScanResult>(
      "GET",
      `/api/v1/databases/${encodeURIComponent(db)}/tables/${encodeURIComponent(table)}/records${suffix}`,
    );
  }

  insertRecord(db: string, table: string, key: string, value: unknown) {
    return this.request<RecordItem>(
      "POST",
      `/api/v1/databases/${encodeURIComponent(db)}/tables/${encodeURIComponent(table)}/records`,
      { key, value },
    );
  }

  updateRecord(db: string, table: string, key: string, value: unknown) {
    return this.request<RecordItem>(
      "PUT",
      `/api/v1/databases/${encodeURIComponent(db)}/tables/${encodeURIComponent(table)}/records/${encodeURIComponent(key)}`,
      { value },
    );
  }

  deleteRecord(db: string, table: string, key: string) {
    return this.request(
      "DELETE",
      `/api/v1/databases/${encodeURIComponent(db)}/tables/${encodeURIComponent(table)}/records/${encodeURIComponent(key)}`,
    );
  }

  compactTable(db: string, table: string) {
    return this.request("POST", `/api/v1/databases/${encodeURIComponent(db)}/tables/${encodeURIComponent(table)}/compact`);
  }

  executeSQL(sql: string, database?: string, params?: unknown[]) {
    const payload = { sql, params: params ?? [] };
    if (database) {
      return this.request<SQLQueryResponse>("POST", `/api/v1/databases/${encodeURIComponent(database)}/query`, payload);
    }
    return this.request<SQLQueryResponse>("POST", "/api/v1/query", payload);
  }

  async listPrepared() {
    const res = await this.request<{ prepared: PreparedStatementItem[] }>("GET", "/api/v1/prepared");
    return res.prepared ?? [];
  }

  prepareSQL(sql: string, database?: string) {
    return this.request<PreparedStatementItem>("POST", "/api/v1/prepared", {
      sql,
      database: database || undefined,
    });
  }

  executePrepared(id: string, params?: unknown[]) {
    return this.request<SQLQueryResponse>(
      "POST",
      `/api/v1/prepared/${encodeURIComponent(id)}/execute`,
      params && params.length > 0 ? { params } : {},
    );
  }

  closePrepared(id: string) {
    return this.request("DELETE", `/api/v1/prepared/${encodeURIComponent(id)}`);
  }

  async listTransactions() {
    const res = await this.request<{ transactions: TransactionItem[] }>("GET", "/api/v1/transactions");
    return res.transactions ?? [];
  }

  beginTransaction(isolationLevel = "SERIALIZABLE") {
    return this.request<TransactionItem>("POST", "/api/v1/transactions", {
      isolation_level: isolationLevel,
    });
  }

  executeTxnSQL(id: number, sql: string, database?: string, params?: unknown[]) {
    const payload: Record<string, unknown> = { database: database || "", sql };
    if (params && params.length > 0) payload.params = params;
    return this.request<SQLQueryResponse>("POST", `/api/v1/transactions/${id}/query`, payload);
  }

  commitTransaction(id: number) {
    return this.request<TransactionItem>("POST", `/api/v1/transactions/${id}/commit`);
  }

  rollbackTransaction(id: number) {
    return this.request<TransactionItem>("POST", `/api/v1/transactions/${id}/rollback`);
  }

  async auditEvents(limit = 50) {
    const res = await this.request<{ events: AuditEventItem[] }>("GET", `/api/v1/admin/audit?limit=${limit}`);
    return res.events ?? [];
  }

  streamUrl() {
    const base = `${this.baseUrl}/api/v1/stream`;
    return this.token ? `${base}?token=${encodeURIComponent(this.token)}` : base;
  }

  async queryHistory() {
    const res = await this.request<{ history: QueryHistoryEntry[] }>("GET", "/api/v1/query/history");
    return res.history ?? [];
  }

  async listIndexes(db: string, table: string) {
    const res = await this.request<{ indexes: IndexInfo[] }>(
      "GET",
      `/api/v1/databases/${encodeURIComponent(db)}/tables/${encodeURIComponent(table)}/indexes`,
    );
    return res.indexes ?? [];
  }

  createIndex(db: string, table: string, name: string, column: string, unique: boolean) {
    return this.request<IndexInfo>(
      "POST",
      `/api/v1/databases/${encodeURIComponent(db)}/tables/${encodeURIComponent(table)}/indexes`,
      { name, column, unique },
    );
  }

  dropIndex(db: string, table: string, indexName: string) {
    return this.request(
      "DELETE",
      `/api/v1/databases/${encodeURIComponent(db)}/tables/${encodeURIComponent(table)}/indexes/${encodeURIComponent(indexName)}`,
    );
  }

  async listUsers() {
    const res = await this.request<{ users: UserItem[] }>("GET", "/api/v1/users");
    return res.users ?? [];
  }

  createUser(username: string, password: string, role: string, allowedDatabases: string[]) {
    return this.request<UserItem>("POST", "/api/v1/users", {
      username,
      password,
      role,
      allowed_databases: allowedDatabases,
    });
  }

  deleteUser(username: string) {
    return this.request("DELETE", `/api/v1/users/${encodeURIComponent(username)}`);
  }

  async listApiKeys() {
    const res = await this.request<{ api_keys: APIKeyItem[] }>("GET", "/api/v1/api-keys");
    return res.api_keys ?? [];
  }

  createApiKey(name: string, role: string, allowedDatabases: string[]) {
    return this.request<CreateAPIKeyResponse>("POST", "/api/v1/api-keys", {
      name,
      role,
      allowed_databases: allowedDatabases,
    });
  }

  revokeApiKey(id: string) {
    return this.request("DELETE", `/api/v1/api-keys/${encodeURIComponent(id)}`);
  }

  monitoring() {
    return this.request<MonitoringResponse>("GET", "/api/v1/admin/monitoring");
  }

  storageUsage() {
    return this.request<StorageUsageResponse>("GET", "/api/v1/admin/storage");
  }

  serverConfig() {
    return this.request<ServerConfigResponse>("GET", "/api/v1/admin/config");
  }

  replicationStatus() {
    return this.request<ReplicationStatusResponse>("GET", "/api/v1/replication/status");
  }

  promoteReplica() {
    return this.request<ReplicationPromoteResponse>("POST", "/api/v1/replication/promote");
  }

  checkpoint() {
    return this.request<{ status: string; last_lsn: number }>("POST", "/api/v1/admin/checkpoint");
  }

  integrity() {
    return this.request<IntegrityResponse>("GET", "/api/v1/admin/integrity");
  }

  async listBackups() {
    const res = await this.request<{ backups: BackupItem[] }>("GET", "/api/v1/admin/backups");
    return res.backups ?? [];
  }

  createBackup(label?: string) {
    return this.request<BackupItem>("POST", "/api/v1/admin/backups", label ? { label } : {});
  }

  restoreBackup(id: string) {
    return this.request<{ status: string; backup: string }>("POST", `/api/v1/admin/backups/${encodeURIComponent(id)}/restore`);
  }

  async cloudPlans() {
    const res = await this.request<{ plans: CloudPlan[] }>("GET", "/api/v1/cloud/plans");
    return res.plans ?? [];
  }

  async listOrgs() {
    const res = await this.request<{ organizations: CloudOrganization[] }>("GET", "/api/v1/cloud/orgs");
    return res.organizations ?? [];
  }

  createOrg(slug: string, name: string, planId = "free") {
    return this.request<CloudOrganization>("POST", "/api/v1/cloud/orgs", { slug, name, plan_id: planId });
  }

  getOrgUsage(orgSlug: string) {
    return this.request<CloudOrgUsage>("GET", `/api/v1/cloud/orgs/${encodeURIComponent(orgSlug)}/usage`);
  }

  createOrgDatabase(orgSlug: string, name: string) {
    return this.request<{ organization: string; name: string; database: string }>(
      "POST",
      `/api/v1/cloud/orgs/${encodeURIComponent(orgSlug)}/databases`,
      { name },
    );
  }

  dropOrgDatabase(orgSlug: string, dbName: string) {
    return this.request(
      "DELETE",
      `/api/v1/cloud/orgs/${encodeURIComponent(orgSlug)}/databases/${encodeURIComponent(dbName)}`,
    );
  }

  updateOrgSubscription(orgSlug: string, planId: string) {
    return this.request<CloudOrganization>(
      "POST",
      `/api/v1/cloud/orgs/${encodeURIComponent(orgSlug)}/subscription`,
      { plan_id: planId },
    );
  }

  async listOrgInvoices(orgSlug: string) {
    const res = await this.request<{ invoices: CloudInvoice[] }>(
      "GET",
      `/api/v1/cloud/orgs/${encodeURIComponent(orgSlug)}/invoices`,
    );
    return res.invoices ?? [];
  }

  generateOrgInvoice(orgSlug: string) {
    return this.request<CloudInvoice>(
      "POST",
      `/api/v1/cloud/orgs/${encodeURIComponent(orgSlug)}/invoices/generate`,
    );
  }
}

export function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  const idx = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), units.length - 1);
  const val = bytes / Math.pow(1024, idx);
  return `${val.toFixed(idx === 0 ? 0 : 2)} ${units[idx]}`;
}
