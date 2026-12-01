package protocol

import (
	"encoding/json"
	"time"
)

// ErrorResponse is the standard error envelope returned by SONA DB HTTP APIs.
type ErrorResponse struct {
	Error ErrorDetail `json:"error"`
}

// ErrorDetail carries machine-readable error code and human-readable message.
type ErrorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// CreateDatabaseRequest creates a new isolated database.
type CreateDatabaseRequest struct {
	Name string `json:"name"`
}

// DatabaseResponse describes a database.
type DatabaseResponse struct {
	Name      string    `json:"name"`
	Tables    int       `json:"tables"`
	CreatedAt time.Time `json:"created_at,omitempty"`
}

// ListDatabasesResponse returns all registered databases.
type ListDatabasesResponse struct {
	Databases []DatabaseResponse `json:"databases"`
}

// CreateTableRequest creates a table inside a database.
type CreateTableRequest struct {
	Name string `json:"name"`
}

// TableResponse describes a table.
type TableResponse struct {
	Database    string `json:"database"`
	Name        string `json:"name"`
	RecordCount int    `json:"record_count"`
}

// ListTablesResponse returns tables belonging to a database.
type ListTablesResponse struct {
	Database string          `json:"database"`
	Tables   []TableResponse `json:"tables"`
}

// InsertRecordRequest inserts a new record into a table.
type InsertRecordRequest struct {
	Key   string          `json:"key"`
	Value json.RawMessage `json:"value"`
}

// UpdateRecordRequest replaces the value of an existing record.
type UpdateRecordRequest struct {
	Value json.RawMessage `json:"value"`
}

// RecordResponse represents a stored record.
type RecordResponse struct {
	Database  string          `json:"database"`
	Table     string          `json:"table"`
	Key       string          `json:"key"`
	Value     json.RawMessage `json:"value"`
	LSN       uint64          `json:"lsn"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// ListRecordsResponse returns active records in a table (optionally filtered/paginated).
type ListRecordsResponse struct {
	Database   string           `json:"database"`
	Table      string           `json:"table"`
	Count      int              `json:"count"`
	TotalCount int              `json:"total_count"`
	Records    []RecordResponse `json:"records"`
}

// HealthResponse reports server and engine status.
type HealthResponse struct {
	Status       string      `json:"status"`
	Engine       string      `json:"engine"`
	Version      string      `json:"version"`
	UptimeSec    float64     `json:"uptime_seconds"`
	Databases    int         `json:"databases"`
	TotalTables  int         `json:"total_tables"`
	TotalRecords int         `json:"total_records"`
	LastLSN      uint64      `json:"last_lsn"`
	BufferStats  BufferStats `json:"buffer_stats"`
}

// BufferStats exposes buffer pool hit/miss metrics.
type BufferStats struct {
	Capacity  int    `json:"capacity"`
	Size      int    `json:"size"`
	Hits      uint64 `json:"hits"`
	Misses    uint64 `json:"misses"`
	Evictions uint64 `json:"evictions"`
}

// CheckpointResponse describes the outcome of a manual WAL checkpoint.
type CheckpointResponse struct {
	Status  string `json:"status"`
	LastLSN uint64 `json:"last_lsn"`
}

// IntegrityResponse summarizes disk storage verification results.
type IntegrityResponse struct {
	Valid          bool     `json:"valid"`
	FilesChecked   int      `json:"files_checked"`
	RecordsChecked int      `json:"records_checked"`
	Errors         []string `json:"errors,omitempty"`
}

// SQLQueryRequest executes a SQL statement optionally scoped to a database.
type SQLQueryRequest struct {
	Database string `json:"database,omitempty"`
	SQL      string `json:"sql"`
	Params   []any  `json:"params,omitempty"`
}

// PrepareSQLRequest prepares and caches a parameterized SQL statement.
type PrepareSQLRequest struct {
	Database string `json:"database,omitempty"`
	SQL      string `json:"sql"`
}

// PrepareSQLResponse returns metadata for a cached prepared statement.
type PrepareSQLResponse struct {
	ID       string `json:"id"`
	Database string `json:"database,omitempty"`
	SQL      string `json:"sql"`
}

// ExecutePreparedRequest executes a prepared statement with positional parameters.
type ExecutePreparedRequest struct {
	Params []any `json:"params,omitempty"`
}

// SQLQueryResponse returns tabular rows, execution plan, and row counts for a SQL query.
type SQLQueryResponse struct {
	Columns      []string `json:"columns,omitempty"`
	Rows         [][]any  `json:"rows,omitempty"`
	RowsAffected int      `json:"rows_affected"`
	Plan         string   `json:"plan,omitempty"`
	Message      string   `json:"message,omitempty"`
	DurationMs   float64  `json:"duration_ms"`
}

// ColumnSchemaDTO describes a SQL column in API responses.
type ColumnSchemaDTO struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	PrimaryKey bool   `json:"primary_key,omitempty"`
	NotNull    bool   `json:"not_null,omitempty"`
	Unique     bool   `json:"unique,omitempty"`
	RefTable   string `json:"ref_table,omitempty"`
	RefColumn  string `json:"ref_column,omitempty"`
}

// ForeignKeyDTO describes a foreign key relationship on a SQL table.
type ForeignKeyDTO struct {
	Column    string `json:"column"`
	RefTable  string `json:"ref_table"`
	RefColumn string `json:"ref_column"`
}

// TableSchemaResponse returns the column layout and constraints of a SQL or KV table.
type TableSchemaResponse struct {
	Database    string            `json:"database"`
	Table       string            `json:"table"`
	Kind        string            `json:"kind,omitempty"`
	PrimaryKey  string            `json:"primary_key,omitempty"`
	Columns     []ColumnSchemaDTO `json:"columns"`
	ForeignKeys []ForeignKeyDTO   `json:"foreign_keys,omitempty"`
}

// CreateIndexRequest creates a B+ Tree index on a table column.
type CreateIndexRequest struct {
	Name   string `json:"name"`
	Column string `json:"column"`
	Unique bool   `json:"unique"`
}

// IndexResponse describes a B+ Tree index on a table.
type IndexResponse struct {
	Name    string `json:"name"`
	Table   string `json:"table"`
	Column  string `json:"column"`
	Unique  bool   `json:"unique"`
	Primary bool   `json:"primary,omitempty"`
}

// ListIndexesResponse returns all B+ Tree indexes on a table.
type ListIndexesResponse struct {
	Database string          `json:"database"`
	Table    string          `json:"table"`
	Indexes  []IndexResponse `json:"indexes"`
}

// BootstrapAdminRequest creates the initial administrator user when auth is first enabled.
type BootstrapAdminRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// LoginRequest exchanges username and password for a signed bearer token.
type LoginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// LoginResponse returns an access token and user metadata.
type LoginResponse struct {
	Token            string   `json:"token"`
	TokenType        string   `json:"token_type"`
	Username         string   `json:"username"`
	Role             string   `json:"role"`
	AllowedDatabases []string `json:"allowed_databases"`
}

// CreateUserRequest creates a new RBAC user.
type CreateUserRequest struct {
	Username         string   `json:"username"`
	Password         string   `json:"password"`
	Role             string   `json:"role"`
	AllowedDatabases []string `json:"allowed_databases"`
}

// UserResponse describes a user without sensitive credentials.
type UserResponse struct {
	Username         string    `json:"username"`
	Role             string    `json:"role"`
	AllowedDatabases []string  `json:"allowed_databases"`
	Disabled         bool      `json:"disabled,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
}

// CreateAPIKeyRequest creates a database-scoped API key.
type CreateAPIKeyRequest struct {
	Name             string   `json:"name"`
	Role             string   `json:"role"`
	AllowedDatabases []string `json:"allowed_databases"`
}

// CreateAPIKeyResponse returns API key metadata and the one-time plaintext secret.
type CreateAPIKeyResponse struct {
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	Prefix           string    `json:"prefix"`
	Key              string    `json:"key"`
	Owner            string    `json:"owner"`
	Role             string    `json:"role"`
	AllowedDatabases []string  `json:"allowed_databases"`
	CreatedAt        time.Time `json:"created_at"`
}

// BeginTxnRequest starts a transaction with an optional isolation level.
type BeginTxnRequest struct {
	IsolationLevel string `json:"isolation_level,omitempty"`
}

// TxnResponse describes an active or completed transaction.
type TxnResponse struct {
	TransactionID  uint64    `json:"transaction_id"`
	IsolationLevel string    `json:"isolation_level"`
	State          string    `json:"state"`
	CreatedAt      time.Time `json:"created_at,omitempty"`
}

// QueryHistoryEntry records an executed SQL statement and its performance metadata.
type QueryHistoryEntry struct {
	ID           uint64    `json:"id"`
	Timestamp    time.Time `json:"timestamp"`
	Actor        string    `json:"actor"`
	Database     string    `json:"database"`
	SQL          string    `json:"sql"`
	Plan         string    `json:"plan,omitempty"`
	RowsAffected int       `json:"rows_affected"`
	DurationMs   float64   `json:"duration_ms"`
	Status       string    `json:"status"`
	Error        string    `json:"error,omitempty"`
}

// MetricSample captures a real-time monitoring snapshot from the server and engine.
type MetricSample struct {
	Timestamp    time.Time `json:"timestamp"`
	LastLSN      uint64    `json:"last_lsn"`
	BufferHits   uint64    `json:"buffer_hits"`
	BufferMisses uint64    `json:"buffer_misses"`
	BufferSize   int       `json:"buffer_size"`
	TotalRecords int       `json:"total_records"`
	RequestCount uint64    `json:"request_count"`
	ErrorCount   uint64    `json:"error_count"`
	AvgLatencyMs float64   `json:"avg_latency_ms"`
}

// MonitoringResponse returns current counters and recent time-series samples.
type MonitoringResponse struct {
	Current HealthResponse `json:"current"`
	Samples []MetricSample `json:"samples"`
}

// TableStorageDTO summarizes disk consumption for a table.
type TableStorageDTO struct {
	Name        string `json:"name"`
	RecordCount int    `json:"record_count"`
	DataBytes   int64  `json:"data_bytes"`
	IndexBytes  int64  `json:"index_bytes"`
	TotalBytes  int64  `json:"total_bytes"`
}

// DatabaseStorageDTO summarizes disk consumption for a database.
type DatabaseStorageDTO struct {
	Name       string            `json:"name"`
	DataBytes  int64             `json:"data_bytes"`
	IndexBytes int64             `json:"index_bytes"`
	TotalBytes int64             `json:"total_bytes"`
	Tables     []TableStorageDTO `json:"tables"`
}

// StorageUsageResponse returns real disk storage breakdown.
type StorageUsageResponse struct {
	TotalBytes int64                `json:"total_bytes"`
	WALBytes   int64                `json:"wal_bytes"`
	DataBytes  int64                `json:"data_bytes"`
	IndexBytes int64                `json:"index_bytes"`
	Databases  []DatabaseStorageDTO `json:"databases"`
}

// CreateBackupRequest triggers a checkpointed backup archive.
type CreateBackupRequest struct {
	Label string `json:"label,omitempty"`
}

// BackupDTO describes a backup archive stored on disk.
type BackupDTO struct {
	ID        string    `json:"id"`
	SizeBytes int64     `json:"size_bytes"`
	CreatedAt time.Time `json:"created_at"`
}

// ServerConfigResponse exposes non-sensitive runtime server settings.
type ServerConfigResponse struct {
	Host               string  `json:"host"`
	Port               int     `json:"port"`
	SyncOnWrite        bool    `json:"sync_on_write"`
	BufferPoolCapacity int     `json:"buffer_pool_capacity"`
	AuthEnabled        bool    `json:"auth_enabled"`
	TLSEnabled         bool    `json:"tls_enabled"`
	RateLimitRPS       float64 `json:"rate_limit_rps"`
	RateLimitBurst     int     `json:"rate_limit_burst"`
	LockTimeoutMs      int64   `json:"lock_timeout_ms"`
	ReadTimeoutMs      int64   `json:"read_timeout_ms"`
	WriteTimeoutMs     int64   `json:"write_timeout_ms"`
	EncryptAtRest      bool    `json:"encrypt_at_rest"`
	NodeRole           string  `json:"node_role"`
	PrimaryURL         string  `json:"primary_url,omitempty"`
	Version            string  `json:"version"`
}

// ReplicationStatusResponse reports node replication state and HA metrics.
type ReplicationStatusResponse struct {
	Role              string            `json:"role"`
	PrimaryURL        string            `json:"primary_url,omitempty"`
	AppliedLSN        uint64            `json:"applied_lsn"`
	LocalLastLSN      uint64            `json:"local_last_lsn"`
	LastSyncAt        *time.Time        `json:"last_sync_at,omitempty"`
	LastError         string            `json:"last_error,omitempty"`
	ReplicaHeartbeats map[string]string `json:"replica_heartbeats,omitempty"`
}

// ReplicationWALResponse streams WAL entries starting after a given LSN.
type ReplicationWALResponse struct {
	LastLSN uint64 `json:"last_lsn"`
	Count   int    `json:"count"`
	Entries any    `json:"entries"`
}

// ReplicationPromoteResponse confirms promoting a replica to primary.
type ReplicationPromoteResponse struct {
	PreviousRole string `json:"previous_role"`
	CurrentRole  string `json:"current_role"`
	AppliedLSN   uint64 `json:"applied_lsn"`
	Message      string `json:"message"`
}

// ReplicationHeartbeatRequest lets a replica register its applied LSN with the primary.
type ReplicationHeartbeatRequest struct {
	ReplicaID  string `json:"replica_id"`
	AppliedLSN uint64 `json:"applied_lsn"`
}
