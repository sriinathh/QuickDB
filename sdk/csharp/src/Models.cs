using System.Text.Json;
using System.Text.Json.Serialization;

namespace QuickDB;

public sealed class QuickClientConfig
{
    public string BaseUrl { get; set; } = "http://127.0.0.1:7070";
    public string Database { get; set; } = "";
    public string ApiKey { get; set; } = "";
    public string Token { get; set; } = "";
    public TimeSpan Timeout { get; set; } = TimeSpan.FromSeconds(10);
    public HttpMessageHandler? Handler { get; set; }
}

public sealed class HealthResponse
{
    [JsonPropertyName("status")] public string Status { get; set; } = "";
    [JsonPropertyName("engine")] public string Engine { get; set; } = "";
    [JsonPropertyName("version")] public string Version { get; set; } = "";
    [JsonPropertyName("uptime_seconds")] public double UptimeSeconds { get; set; }
    [JsonPropertyName("databases")] public int Databases { get; set; }
    [JsonPropertyName("total_tables")] public int TotalTables { get; set; }
    [JsonPropertyName("total_records")] public int TotalRecords { get; set; }
    [JsonPropertyName("last_lsn")] public ulong LastLsn { get; set; }
}

public sealed class LoginResponse
{
    [JsonPropertyName("token")] public string Token { get; set; } = "";
    [JsonPropertyName("token_type")] public string TokenType { get; set; } = "Bearer";
    [JsonPropertyName("username")] public string Username { get; set; } = "";
    [JsonPropertyName("role")] public string Role { get; set; } = "";
    [JsonPropertyName("allowed_databases")] public List<string> AllowedDatabases { get; set; } = [];
}

public sealed class DatabaseInfo
{
    [JsonPropertyName("name")] public string Name { get; set; } = "";
    [JsonPropertyName("tables")] public int Tables { get; set; }
}

public sealed class TableInfo
{
    [JsonPropertyName("database")] public string Database { get; set; } = "";
    [JsonPropertyName("name")] public string Name { get; set; } = "";
    [JsonPropertyName("record_count")] public int RecordCount { get; set; }
}

public sealed class QuickRecord<T>
{
    [JsonPropertyName("database")] public string Database { get; set; } = "";
    [JsonPropertyName("table")] public string Table { get; set; } = "";
    [JsonPropertyName("key")] public string Key { get; set; } = "";
    [JsonPropertyName("value")] public T? Value { get; set; }
    [JsonPropertyName("lsn")] public ulong Lsn { get; set; }
    [JsonPropertyName("updated_at")] public string UpdatedAt { get; set; } = "";
}

public sealed class QueryResult
{
    [JsonPropertyName("columns")] public List<string>? Columns { get; set; }
    [JsonPropertyName("rows")] public List<List<JsonElement>>? Rows { get; set; }
    [JsonPropertyName("rows_affected")] public int RowsAffected { get; set; }
    [JsonPropertyName("plan")] public string? Plan { get; set; }
    [JsonPropertyName("message")] public string? Message { get; set; }
    [JsonPropertyName("duration_ms")] public double DurationMs { get; set; }
}

public sealed class PreparedStatementInfo
{
    [JsonPropertyName("id")] public string Id { get; set; } = "";
    [JsonPropertyName("database")] public string? Database { get; set; }
    [JsonPropertyName("sql")] public string Sql { get; set; } = "";
}

public sealed class ReplicationStatus
{
    [JsonPropertyName("role")] public string Role { get; set; } = "";
    [JsonPropertyName("primary_url")] public string? PrimaryUrl { get; set; }
    [JsonPropertyName("applied_lsn")] public ulong AppliedLsn { get; set; }
    [JsonPropertyName("local_last_lsn")] public ulong LocalLastLsn { get; set; }
    [JsonPropertyName("last_sync_at")] public string? LastSyncAt { get; set; }
    [JsonPropertyName("last_error")] public string? LastError { get; set; }
    [JsonPropertyName("replica_heartbeats")] public Dictionary<string, string>? ReplicaHeartbeats { get; set; }
}

public sealed class TransactionInfo
{
    [JsonPropertyName("transaction_id")] public ulong TransactionId { get; set; }
    [JsonPropertyName("isolation_level")] public string IsolationLevel { get; set; } = "SERIALIZABLE";
    [JsonPropertyName("state")] public string State { get; set; } = "ACTIVE";
}
