import { QuickError, QuickTimeoutError } from "./errors.ts";
import type {
  DatabaseInfo,
  HealthResponse,
  IsolationLevel,
  LoginResponse,
  PreparedStatementInfo,
  QueryResult,
  ReplicationStatus,
  QuickClientConfig,
  QuickRecord,
  TableInfo,
  TransactionInfo,
} from "./types.ts";

export class QuickTransaction {
  private readonly client: QuickClient;
  readonly id: number;
  readonly isolationLevel: IsolationLevel;
  state: string;

  constructor(client: QuickClient, info: TransactionInfo) {
    this.client = client;
    this.id = info.transaction_id;
    this.isolationLevel = info.isolation_level;
    this.state = info.state;
  }

  async query(sql: string, database?: string): Promise<QueryResult> {
    const db = this.client.resolveDatabase(database);
    return this.client.request<QueryResult>("POST", `/api/v1/transactions/${this.id}/query`, {
      database: db,
      sql,
    });
  }

  async commit(): Promise<void> {
    const res = await this.client.request<TransactionInfo>(
      "POST",
      `/api/v1/transactions/${this.id}/commit`,
    );
    this.state = res.state;
  }

  async rollback(): Promise<void> {
    const res = await this.client.request<TransactionInfo>(
      "POST",
      `/api/v1/transactions/${this.id}/rollback`,
    );
    this.state = res.state;
  }
}

export class QuickClient {
  private readonly baseUrl: string;
  private database: string;
  private apiKey: string;
  private token: string;
  private readonly timeoutMs: number;
  private readonly fetchImpl: typeof globalThis.fetch;

  constructor(config: QuickClientConfig = {}) {
    this.baseUrl = (config.baseUrl ?? "http://127.0.0.1:7070").replace(/\/+$/, "");
    this.database = (config.database ?? "").trim();
    this.apiKey = (config.apiKey ?? "").trim();
    this.token = (config.token ?? "").trim();
    this.timeoutMs = config.timeoutMs ?? 10_000;
    this.fetchImpl = config.fetchImpl ?? globalThis.fetch;
  }

  useDatabase(name: string): this {
    this.database = name.trim();
    return this;
  }

  setApiKey(apiKey: string): this {
    this.apiKey = apiKey.trim();
    return this;
  }

  setToken(token: string): this {
    this.token = token.trim();
    return this;
  }

  resolveDatabase(override?: string): string {
    const db = (override ?? this.database).trim();
    if (!db) {
      throw new Error("quickdb: no database selected; call useDatabase() or pass database");
    }
    return db;
  }

  async login(username: string, password: string): Promise<LoginResponse> {
    const res = await this.request<LoginResponse>("POST", "/api/v1/auth/login", {
      username,
      password,
    });
    this.token = res.token;
    return res;
  }

  async health(): Promise<HealthResponse> {
    return this.request<HealthResponse>("GET", "/healthz");
  }

  async createDatabase(name: string): Promise<DatabaseInfo> {
    return this.request<DatabaseInfo>("POST", "/api/v1/databases", { name });
  }

  async dropDatabase(name: string): Promise<void> {
    await this.request("DELETE", `/api/v1/databases/${encodeURIComponent(name)}`);
  }

  async listDatabases(): Promise<DatabaseInfo[]> {
    const res = await this.request<{ databases: DatabaseInfo[] }>("GET", "/api/v1/databases");
    return res.databases ?? [];
  }

  async createTable(table: string, database?: string): Promise<TableInfo> {
    const db = this.resolveDatabase(database);
    return this.request<TableInfo>(
      "POST",
      `/api/v1/databases/${encodeURIComponent(db)}/tables`,
      { name: table },
    );
  }

  async dropTable(table: string, database?: string): Promise<void> {
    const db = this.resolveDatabase(database);
    await this.request(
      "DELETE",
      `/api/v1/databases/${encodeURIComponent(db)}/tables/${encodeURIComponent(table)}`,
    );
  }

  async listTables(database?: string): Promise<TableInfo[]> {
    const db = this.resolveDatabase(database);
    const res = await this.request<{ tables: TableInfo[] }>(
      "GET",
      `/api/v1/databases/${encodeURIComponent(db)}/tables`,
    );
    return res.tables ?? [];
  }

  async insert<T = unknown>(
    table: string,
    key: string,
    value: T,
    database?: string,
  ): Promise<QuickRecord<T>> {
    const db = this.resolveDatabase(database);
    return this.request<QuickRecord<T>>(
      "POST",
      `/api/v1/databases/${encodeURIComponent(db)}/tables/${encodeURIComponent(table)}/records`,
      { key, value },
    );
  }

  async get<T = unknown>(
    table: string,
    key: string,
    database?: string,
  ): Promise<QuickRecord<T>> {
    const db = this.resolveDatabase(database);
    return this.request<QuickRecord<T>>(
      "GET",
      `/api/v1/databases/${encodeURIComponent(db)}/tables/${encodeURIComponent(table)}/records/${encodeURIComponent(key)}`,
    );
  }

  async update<T = unknown>(
    table: string,
    key: string,
    value: T,
    database?: string,
  ): Promise<QuickRecord<T>> {
    const db = this.resolveDatabase(database);
    return this.request<QuickRecord<T>>(
      "PUT",
      `/api/v1/databases/${encodeURIComponent(db)}/tables/${encodeURIComponent(table)}/records/${encodeURIComponent(key)}`,
      { value },
    );
  }

  async delete(table: string, key: string, database?: string): Promise<void> {
    const db = this.resolveDatabase(database);
    await this.request(
      "DELETE",
      `/api/v1/databases/${encodeURIComponent(db)}/tables/${encodeURIComponent(table)}/records/${encodeURIComponent(key)}`,
    );
  }

  async scan<T = unknown>(table: string, database?: string): Promise<QuickRecord<T>[]> {
    const db = this.resolveDatabase(database);
    const res = await this.request<{ records: QuickRecord<T>[] }>(
      "GET",
      `/api/v1/databases/${encodeURIComponent(db)}/tables/${encodeURIComponent(table)}/records`,
    );
    return res.records ?? [];
  }

  async query(sql: string, database?: string, params?: unknown[]): Promise<QueryResult> {
    const db = (database ?? this.database).trim();
    const payload = params && params.length > 0 ? { sql, params } : { sql };
    if (db) {
      return this.request<QueryResult>(
        "POST",
        `/api/v1/databases/${encodeURIComponent(db)}/query`,
        payload,
      );
    }
    return this.request<QueryResult>("POST", "/api/v1/query", payload);
  }

  async prepare(sql: string, database?: string): Promise<PreparedStatementInfo> {
    const db = (database ?? this.database).trim();
    return this.request<PreparedStatementInfo>("POST", "/api/v1/prepared", {
      database: db || undefined,
      sql,
    });
  }

  async executePrepared(id: string, params?: unknown[]): Promise<QueryResult> {
    return this.request<QueryResult>(
      "POST",
      `/api/v1/prepared/${encodeURIComponent(id)}/execute`,
      params && params.length > 0 ? { params } : {},
    );
  }

  async closePrepared(id: string): Promise<void> {
    await this.request("DELETE", `/api/v1/prepared/${encodeURIComponent(id)}`);
  }

  async replicationStatus(): Promise<ReplicationStatus> {
    return this.request<ReplicationStatus>("GET", "/api/v1/replication/status");
  }

  async beginTransaction(isolationLevel?: IsolationLevel): Promise<QuickTransaction> {
    const body = isolationLevel ? { isolation_level: isolationLevel } : undefined;
    const info = await this.request<TransactionInfo>("POST", "/api/v1/transactions", body);
    return new QuickTransaction(this, info);
  }

  async request<T = unknown>(method: string, path: string, body?: unknown): Promise<T> {
    const headers: Record<string, string> = {};
    if (body !== undefined) {
      headers["Content-Type"] = "application/json";
    }
    if (this.apiKey) {
      headers["X-API-Key"] = this.apiKey;
    } else if (this.token) {
      headers["Authorization"] = `Bearer ${this.token}`;
    }

    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), this.timeoutMs);

    try {
      const resp = await this.fetchImpl(`${this.baseUrl}${path}`, {
        method,
        headers,
        body: body !== undefined ? JSON.stringify(body) : undefined,
        signal: controller.signal,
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
          // Non-JSON error body; keep raw text.
        }
        throw new QuickError(resp.status, code, message);
      }

      if (!text.trim()) {
        return undefined as T;
      }
      return JSON.parse(text) as T;
    } catch (err) {
      if (err instanceof QuickError) {
        throw err;
      }
      if (err instanceof Error && err.name === "AbortError") {
        throw new QuickTimeoutError(this.timeoutMs);
      }
      throw err;
    } finally {
      clearTimeout(timer);
    }
  }
}
