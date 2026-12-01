export type StudioPage =
  | "overview"
  | "databases"
  | "tables"
  | "sql-editor"
  | "query-history"
  | "data-explorer"
  | "connections"
  | "docs"
  | "monitoring"
  | "settings";

export interface ReadinessResponse {
  status: string;
  engine?: string;
  ready?: boolean;
  [key: string]: unknown;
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
  buffer_stats: {
    capacity: number;
    size: number;
    hits: number;
    misses: number;
    evictions: number;
  };
}

export interface AuthStatus {
  auth_enabled: boolean;
  has_users: boolean;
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

export interface RecordItem {
  database: string;
  table: string;
  key: string;
  value: unknown;
  lsn: number;
  updated_at: string;
}

export interface TableSchema {
  database: string;
  table: string;
  kind?: "sql" | "kv";
  primary_key?: string;
  columns: Array<{
    name: string;
    type: string;
    primary_key?: boolean;
    not_null?: boolean;
    unique?: boolean;
    ref_table?: string;
    ref_column?: string;
  }>;
  foreign_keys?: Array<{
    column: string;
    ref_table: string;
    ref_column: string;
  }>;
}

export interface DatabaseOverviewResponse {
  database: string;
  tables: Array<{
    name: string;
    kind: "sql" | "kv";
    record_count: number;
    primary_key?: string;
    columns: TableSchema["columns"];
    foreign_keys?: TableSchema["foreign_keys"];
    indexes: IndexInfo[];
  }>;
}

export interface RecordScanResult {
  database: string;
  table: string;
  count: number;
  total_count: number;
  records: RecordItem[];
}

export interface PreparedStatementItem {
  id: string;
  database?: string;
  sql: string;
}

export interface TransactionItem {
  transaction_id: number;
  isolation_level: string;
  state: string;
  created_at?: string;
}

export interface AuditEventItem {
  timestamp: string;
  actor: string;
  action: string;
  resource?: string;
  database?: string;
  outcome: string;
  remote_ip?: string;
  detail?: string;
}

export interface TelemetryStreamPayload {
  timestamp: string;
  health: HealthResponse;
  replication: ReplicationStatusResponse;
  active_txns: number;
  prepared_count: number;
  recent_history?: QueryHistoryEntry[];
}

export interface IndexInfo {
  name: string;
  table: string;
  column: string;
  unique: boolean;
  primary?: boolean;
}

export interface SQLQueryResponse {
  columns?: string[];
  rows?: unknown[][];
  rows_affected: number;
  plan?: string;
  message?: string;
  duration_ms: number;
}

export interface QueryHistoryEntry {
  id: number;
  timestamp: string;
  actor: string;
  database: string;
  sql: string;
  plan?: string;
  rows_affected: number;
  duration_ms: number;
  status: string;
  error?: string;
}

export interface UserItem {
  username: string;
  role: string;
  allowed_databases: string[];
  disabled?: boolean;
  created_at: string;
}

export interface APIKeyItem {
  id: string;
  name: string;
  prefix: string;
  owner: string;
  role: string;
  allowed_databases: string[];
  revoked?: boolean;
  created_at: string;
}

export interface CreateAPIKeyResponse extends APIKeyItem {
  key: string;
}

export interface MetricSample {
  timestamp: string;
  last_lsn: number;
  buffer_hits: number;
  buffer_misses: number;
  buffer_size: number;
  total_records: number;
  request_count: number;
  error_count: number;
  avg_latency_ms: number;
}

export interface MonitoringResponse {
  current: HealthResponse;
  samples: MetricSample[];
}

export interface StorageUsageResponse {
  total_bytes: number;
  wal_bytes: number;
  data_bytes: number;
  index_bytes: number;
  databases: Array<{
    name: string;
    data_bytes: number;
    index_bytes: number;
    total_bytes: number;
    tables: Array<{
      name: string;
      record_count: number;
      data_bytes: number;
      index_bytes: number;
      total_bytes: number;
    }>;
  }>;
}

export interface BackupItem {
  id: string;
  size_bytes: number;
  created_at: string;
}

export interface ServerConfigResponse {
  host: string;
  port: number;
  sync_on_write: boolean;
  buffer_pool_capacity: number;
  auth_enabled: boolean;
  tls_enabled: boolean;
  rate_limit_rps: number;
  rate_limit_burst: number;
  lock_timeout_ms: number;
  read_timeout_ms: number;
  write_timeout_ms: number;
  encrypt_at_rest: boolean;
  node_role: string;
  primary_url?: string;
  version: string;
}

export interface ReplicationStatusResponse {
  role: string;
  primary_url?: string;
  applied_lsn: number;
  local_last_lsn: number;
  last_sync_at?: string;
  last_error?: string;
  replica_heartbeats?: Record<string, string>;
}

export interface ReplicationPromoteResponse {
  previous_role: string;
  current_role: string;
  applied_lsn: number;
  message: string;
}

export interface IntegrityResponse {
  valid: boolean;
  files_checked: number;
  records_checked: number;
  errors?: string[];
}

export interface CloudPlan {
  id: string;
  name: string;
  max_databases: number;
  storage_quota_bytes: number;
  monthly_base_cents: number;
  price_per_gb_month_cents: number;
  price_per_100k_query_cents: number;
}

export interface CloudOrganization {
  slug: string;
  name: string;
  owner: string;
  members: string[];
  plan_id: string;
  max_databases: number;
  storage_quota_bytes: number;
  databases: string[];
  query_count: number;
  created_at: string;
}

export interface CloudOrgUsage {
  org_slug: string;
  plan_id: string;
  database_count: number;
  max_databases: number;
  storage_used_bytes: number;
  storage_quota_bytes: number;
  storage_used_pct: number;
  query_count: number;
}

export interface CloudInvoice {
  id: string;
  org_slug: string;
  plan_id: string;
  storage_bytes: number;
  query_count: number;
  total_cents: number;
  status: string;
  generated_at: string;
  line_items: Array<{
    description: string;
    quantity: string;
    amount_cents: number;
  }>;
}
