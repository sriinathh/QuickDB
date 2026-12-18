export interface QuickClientConfig {
  baseUrl?: string;
  database?: string;
  apiKey?: string;
  token?: string;
  timeoutMs?: number;
  fetchImpl?: typeof globalThis.fetch;
}

export interface HealthResponse {
  status: string;
  engine: string;
  version: string;
  uptime_seconds: number;
  databases: number;
  total_tables: number;
  total_records: number;
  last_lsn: number;
}

export interface LoginResponse {
  token: string;
  token_type: string;
  username: string;
  role: string;
  allowed_databases: string[];
}

export interface DatabaseInfo {
  name: string;
  tables: number;
  created_at?: string;
}

export interface TableInfo {
  database: string;
  name: string;
  record_count: number;
}

export interface QuickRecord<T = unknown> {
  database: string;
  table: string;
  key: string;
  value: T;
  lsn: number;
  updated_at: string;
}

export interface QueryResult {
  columns?: string[];
  rows?: unknown[][];
  rows_affected: number;
  plan?: string;
  message?: string;
  duration_ms: number;
}

export type IsolationLevel =
  | "READ COMMITTED"
  | "REPEATABLE READ"
  | "SERIALIZABLE";

export interface TransactionInfo {
  transaction_id: number;
  isolation_level: IsolationLevel;
  state: string;
  created_at?: string;
}

export interface PreparedStatementInfo {
  id: string;
  database?: string;
  sql: string;
}

export interface ReplicationStatus {
  role: string;
  primary_url?: string;
  applied_lsn: number;
  local_last_lsn: number;
  last_sync_at?: string;
  last_error?: string;
  replica_heartbeats?: Record<string, string>;
}
