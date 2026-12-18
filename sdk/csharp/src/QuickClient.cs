using System.Net;
using System.Net.Http.Headers;
using System.Text;
using System.Text.Json;
using System.Text.Json.Serialization;

namespace QuickDB;

public sealed class QuickTransaction : IAsyncDisposable
{
    private readonly QuickClient _client;
    public ulong Id { get; }
    public string IsolationLevel { get; }
    public string State { get; private set; }

    internal QuickTransaction(QuickClient client, TransactionInfo info)
    {
        _client = client;
        Id = info.TransactionId;
        IsolationLevel = info.IsolationLevel;
        State = info.State;
    }

    public Task<QueryResult> QueryAsync(string sql, string? databaseOverride = null, CancellationToken ct = default)
    {
        var db = _client.ResolveDatabase(databaseOverride);
        return _client.SendAsync<QueryResult>(
            HttpMethod.Post,
            $"/api/v1/transactions/{Id}/query",
            new { database = db, sql },
            ct)!;
    }

    public async Task CommitAsync(CancellationToken ct = default)
    {
        var info = await _client.SendAsync<TransactionInfo>(HttpMethod.Post, $"/api/v1/transactions/{Id}/commit", null, ct);
        State = info?.State ?? "COMMITTED";
    }

    public async Task RollbackAsync(CancellationToken ct = default)
    {
        var info = await _client.SendAsync<TransactionInfo>(HttpMethod.Post, $"/api/v1/transactions/{Id}/rollback", null, ct);
        State = info?.State ?? "ABORTED";
    }

    public async ValueTask DisposeAsync()
    {
        if (State == "ACTIVE")
        {
            try { await RollbackAsync(); } catch { }
        }
    }
}

public sealed class QuickClient : IDisposable
{
    private readonly string _baseUrl;
    private readonly HttpClient _http;
    private readonly TimeSpan _timeout;
    private string _database;
    private string _apiKey;
    private string _token;

    public QuickClient(QuickClientConfig? config = null)
    {
        config ??= new QuickClientConfig();
        _baseUrl = config.BaseUrl.TrimEnd('/');
        _database = config.Database.Trim();
        _apiKey = config.ApiKey.Trim();
        _token = config.Token.Trim();
        _timeout = config.Timeout <= TimeSpan.Zero ? TimeSpan.FromSeconds(10) : config.Timeout;
        _http = config.Handler is not null ? new HttpClient(config.Handler, disposeHandler: false) : new HttpClient();
        _http.Timeout = Timeout.InfiniteTimeSpan;
    }

    public QuickClient UseDatabase(string database)
    {
        _database = database.Trim();
        return this;
    }

    public QuickClient SetApiKey(string apiKey)
    {
        _apiKey = apiKey.Trim();
        return this;
    }

    public QuickClient SetToken(string token)
    {
        _token = token.Trim();
        return this;
    }

    public async Task<LoginResponse> LoginAsync(string username, string password, CancellationToken ct = default)
    {
        var res = await SendAsync<LoginResponse>(HttpMethod.Post, "/api/v1/auth/login", new { username, password }, ct)
            ?? throw new QuickException(500, "INTERNAL", "empty login response");
        _token = res.Token;
        return res;
    }

    public Task<HealthResponse> HealthAsync(CancellationToken ct = default) =>
        SendAsync<HealthResponse>(HttpMethod.Get, "/healthz", null, ct)!;

    public Task<DatabaseInfo> CreateDatabaseAsync(string name, CancellationToken ct = default) =>
        SendAsync<DatabaseInfo>(HttpMethod.Post, "/api/v1/databases", new { name }, ct)!;

    public async Task DropDatabaseAsync(string name, CancellationToken ct = default) =>
        await SendAsync<object>(HttpMethod.Delete, $"/api/v1/databases/{Uri.EscapeDataString(name)}", null, ct);

    public async Task<List<DatabaseInfo>> ListDatabasesAsync(CancellationToken ct = default)
    {
        var res = await SendAsync<DatabasesEnvelope>(HttpMethod.Get, "/api/v1/databases", null, ct);
        return res?.Databases ?? [];
    }

    public Task<TableInfo> CreateTableAsync(string table, string? databaseOverride = null, CancellationToken ct = default)
    {
        var db = ResolveDatabase(databaseOverride);
        return SendAsync<TableInfo>(HttpMethod.Post, $"/api/v1/databases/{Uri.EscapeDataString(db)}/tables", new { name = table }, ct)!;
    }

    public async Task DropTableAsync(string table, string? databaseOverride = null, CancellationToken ct = default)
    {
        var db = ResolveDatabase(databaseOverride);
        await SendAsync<object>(HttpMethod.Delete, $"/api/v1/databases/{Uri.EscapeDataString(db)}/tables/{Uri.EscapeDataString(table)}", null, ct);
    }

    public async Task<List<TableInfo>> ListTablesAsync(string? databaseOverride = null, CancellationToken ct = default)
    {
        var db = ResolveDatabase(databaseOverride);
        var res = await SendAsync<TablesEnvelope>(HttpMethod.Get, $"/api/v1/databases/{Uri.EscapeDataString(db)}/tables", null, ct);
        return res?.Tables ?? [];
    }

    public Task<QuickRecord<T>> InsertAsync<T>(string table, string key, T value, string? databaseOverride = null, CancellationToken ct = default)
    {
        var db = ResolveDatabase(databaseOverride);
        return SendAsync<QuickRecord<T>>(HttpMethod.Post, $"/api/v1/databases/{Uri.EscapeDataString(db)}/tables/{Uri.EscapeDataString(table)}/records", new { key, value }, ct)!;
    }

    public Task<QuickRecord<T>> GetAsync<T>(string table, string key, string? databaseOverride = null, CancellationToken ct = default)
    {
        var db = ResolveDatabase(databaseOverride);
        return SendAsync<QuickRecord<T>>(HttpMethod.Get, $"/api/v1/databases/{Uri.EscapeDataString(db)}/tables/{Uri.EscapeDataString(table)}/records/{Uri.EscapeDataString(key)}", null, ct)!;
    }

    public Task<QuickRecord<T>> UpdateAsync<T>(string table, string key, T value, string? databaseOverride = null, CancellationToken ct = default)
    {
        var db = ResolveDatabase(databaseOverride);
        return SendAsync<QuickRecord<T>>(HttpMethod.Put, $"/api/v1/databases/{Uri.EscapeDataString(db)}/tables/{Uri.EscapeDataString(table)}/records/{Uri.EscapeDataString(key)}", new { value }, ct)!;
    }

    public async Task DeleteAsync(string table, string key, string? databaseOverride = null, CancellationToken ct = default)
    {
        var db = ResolveDatabase(databaseOverride);
        await SendAsync<object>(HttpMethod.Delete, $"/api/v1/databases/{Uri.EscapeDataString(db)}/tables/{Uri.EscapeDataString(table)}/records/{Uri.EscapeDataString(key)}", null, ct);
    }

    public async Task<List<QuickRecord<T>>> ScanAsync<T>(string table, string? databaseOverride = null, CancellationToken ct = default)
    {
        var db = ResolveDatabase(databaseOverride);
        var res = await SendAsync<RecordsEnvelope<T>>(HttpMethod.Get, $"/api/v1/databases/{Uri.EscapeDataString(db)}/tables/{Uri.EscapeDataString(table)}/records", null, ct);
        return res?.Records ?? [];
    }

    public Task<QueryResult> QueryAsync(string sql, string? databaseOverride = null, IReadOnlyList<object?>? parameters = null, CancellationToken ct = default)
    {
        var db = (databaseOverride ?? _database).Trim();
        object payload = parameters is { Count: > 0 } ? new { sql, @params = parameters } : new { sql };
        var path = string.IsNullOrEmpty(db) ? "/api/v1/query" : $"/api/v1/databases/{Uri.EscapeDataString(db)}/query";
        return SendAsync<QueryResult>(HttpMethod.Post, path, payload, ct)!;
    }

    public Task<PreparedStatementInfo> PrepareAsync(string sql, string? databaseOverride = null, CancellationToken ct = default)
    {
        var db = (databaseOverride ?? _database).Trim();
        object payload = string.IsNullOrEmpty(db) ? new { sql } : new { database = db, sql };
        return SendAsync<PreparedStatementInfo>(HttpMethod.Post, "/api/v1/prepared", payload, ct)!;
    }

    public Task<QueryResult> ExecutePreparedAsync(string id, IReadOnlyList<object?>? parameters = null, CancellationToken ct = default)
    {
        object payload = parameters is { Count: > 0 } ? new { @params = parameters } : new { };
        return SendAsync<QueryResult>(HttpMethod.Post, $"/api/v1/prepared/{Uri.EscapeDataString(id)}/execute", payload, ct)!;
    }

    public async Task ClosePreparedAsync(string id, CancellationToken ct = default) =>
        await SendAsync<object>(HttpMethod.Delete, $"/api/v1/prepared/{Uri.EscapeDataString(id)}", null, ct);

    public Task<ReplicationStatus> ReplicationStatusAsync(CancellationToken ct = default) =>
        SendAsync<ReplicationStatus>(HttpMethod.Get, "/api/v1/replication/status", null, ct)!;

    public async Task<QuickTransaction> BeginTransactionAsync(string? isolationLevel = null, CancellationToken ct = default)
    {
        object? body = string.IsNullOrWhiteSpace(isolationLevel) ? null : new { isolation_level = isolationLevel };
        var info = await SendAsync<TransactionInfo>(HttpMethod.Post, "/api/v1/transactions", body, ct)
            ?? throw new QuickException(500, "INTERNAL", "empty transaction response");
        return new QuickTransaction(this, info);
    }

    internal string ResolveDatabase(string? databaseOverride)
    {
        var db = (databaseOverride ?? _database).Trim();
        if (string.IsNullOrEmpty(db))
        {
            throw new InvalidOperationException("quickdb: no database selected; call UseDatabase() or pass databaseOverride");
        }
        return db;
    }

    internal async Task<T?> SendAsync<T>(HttpMethod method, string path, object? body, CancellationToken ct)
    {
        using var req = new HttpRequestMessage(method, _baseUrl + path);
        if (body is not null)
        {
            var json = JsonSerializer.Serialize(body);
            req.Content = new StringContent(json, Encoding.UTF8, "application/json");
        }
        if (!string.IsNullOrEmpty(_apiKey))
        {
            req.Headers.Add("X-API-Key", _apiKey);
        }
        else if (!string.IsNullOrEmpty(_token))
        {
            req.Headers.Authorization = new AuthenticationHeaderValue("Bearer", _token);
        }

        using var timeoutCts = CancellationTokenSource.CreateLinkedTokenSource(ct);
        timeoutCts.CancelAfter(_timeout);

        HttpResponseMessage resp;
        try
        {
            resp = await _http.SendAsync(req, timeoutCts.Token);
        }
        catch (OperationCanceledException) when (!ct.IsCancellationRequested)
        {
            throw new QuickTimeoutException(_timeout);
        }

        using (resp)
        {
            var text = await resp.Content.ReadAsStringAsync(ct);
            if (!resp.IsSuccessStatusCode)
            {
                var code = "";
                var msg = string.IsNullOrWhiteSpace(text) ? resp.ReasonPhrase ?? "HTTP Error" : text;
                try
                {
                    var envelope = JsonSerializer.Deserialize<ErrorEnvelope>(text);
                    if (!string.IsNullOrWhiteSpace(envelope?.Error?.Message))
                    {
                        code = envelope.Error.Code ?? "";
                        msg = envelope.Error.Message!;
                    }
                }
                catch { }
                throw new QuickException((int)resp.StatusCode, code, msg);
            }

            if (string.IsNullOrWhiteSpace(text) || typeof(T) == typeof(object))
            {
                return default;
            }
            return JsonSerializer.Deserialize<T>(text);
        }
    }

    public void Dispose() => _http.Dispose();

    private sealed class DatabasesEnvelope { [JsonPropertyName("databases")] public List<DatabaseInfo>? Databases { get; set; } }
    private sealed class TablesEnvelope { [JsonPropertyName("tables")] public List<TableInfo>? Tables { get; set; } }
    private sealed class RecordsEnvelope<T> { [JsonPropertyName("records")] public List<QuickRecord<T>>? Records { get; set; } }
    private sealed class ErrorEnvelope { [JsonPropertyName("error")] public ErrorDetail? Error { get; set; } }
    private sealed class ErrorDetail
    {
        [JsonPropertyName("code")] public string? Code { get; set; }
        [JsonPropertyName("message")] public string? Message { get; set; }
    }
}
