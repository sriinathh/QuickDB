using System.Net;
using System.Text;
using System.Text.Json;
using QuickDB;

internal static class Program
{
    public static async Task Main()
    {
        var mock = new MockHandler();
        using var client = new QuickClient(new QuickClientConfig { Handler = mock });

        var login = await client.LoginAsync("csdev", "Pass#1234");
        if (login.Token != "cs_tok_1") throw new Exception("login failed");

        client.UseDatabase("app");
        await client.InsertAsync("users", "u1", new Dictionary<string, object> { ["name"] = "Ada" });
        await client.UpdateAsync("users", "u1", new Dictionary<string, object> { ["name"] = "Ada Lovelace" });
        var got = await client.GetAsync<Dictionary<string, string>>("users", "u1");
        if (got.Value?["name"] != "Ada Lovelace") throw new Exception("get mismatch");

        await client.DeleteAsync("users", "u1");
        bool threw404 = false;
        try { await client.GetAsync<Dictionary<string, string>>("users", "u1"); }
        catch (QuickException ex) when (ex.StatusCode == 404 && ex.Code == "NOT_FOUND") { threw404 = true; }
        if (!threw404) throw new Exception("expected 404 QuickException");

        var q = await client.QueryAsync("SELECT id, name FROM users WHERE id = $1;", null, [42]);
        if (q.RowsAffected != 1) throw new Exception("query failed");

        var prep = await client.PrepareAsync("SELECT id FROM users WHERE id = $1");
        var prepRes = await client.ExecutePreparedAsync(prep.Id, [77]);
        if (prepRes.RowsAffected != 1) throw new Exception("prepared exec failed");
        await client.ClosePreparedAsync(prep.Id);

        var rep = await client.ReplicationStatusAsync();
        if (rep.Role != "primary") throw new Exception("replication status failed");

        await using (var txn = await client.BeginTransactionAsync("SERIALIZABLE"))
        {
            await txn.CommitAsync();
            if (txn.State != "COMMITTED") throw new Exception("commit failed");
        }
        if (mock.LastAuth != "Bearer cs_tok_1") throw new Exception("auth header mismatch");

        using var timeoutClient = new QuickClient(new QuickClientConfig { Timeout = TimeSpan.FromMilliseconds(50), Handler = new TimeoutHandler() });
        bool timedOut = false;
        try { await timeoutClient.HealthAsync(); }
        catch (QuickTimeoutException) { timedOut = true; }
        if (!timedOut) throw new Exception("expected QuickTimeoutException");

        Console.WriteLine("C# SDK tests passed!");
    }
}

internal sealed class MockHandler : HttpMessageHandler
{
    private readonly Dictionary<string, JsonElement> _store = new();
    public string? LastAuth { get; private set; }

    protected override async Task<HttpResponseMessage> SendAsync(HttpRequestMessage request, CancellationToken cancellationToken)
    {
        if (request.Headers.Authorization is not null)
        {
            LastAuth = request.Headers.Authorization.ToString();
        }
        var path = request.RequestUri?.AbsolutePath ?? "";
        var body = request.Content is not null ? await request.Content.ReadAsStringAsync(cancellationToken) : "";

        if (path == "/api/v1/auth/login" && request.Method == HttpMethod.Post)
        {
            return JsonResp(HttpStatusCode.OK, new { token = "cs_tok_1", token_type = "Bearer", username = "csdev", role = "developer", allowed_databases = new[] { "app" } });
        }
        if (path == "/api/v1/databases/app/tables/users/records" && request.Method == HttpMethod.Post)
        {
            using var doc = JsonDocument.Parse(body);
            var key = doc.RootElement.GetProperty("key").GetString()!;
            _store[key] = doc.RootElement.GetProperty("value").Clone();
            return JsonResp(HttpStatusCode.Created, new { database = "app", table = "users", key, value = _store[key], lsn = 1, updated_at = "2026-12-01T00:00:00Z" });
        }
        if (path == "/api/v1/databases/app/tables/users/records/u1" && request.Method == HttpMethod.Get)
        {
            if (!_store.TryGetValue("u1", out var val))
            {
                return JsonResp(HttpStatusCode.NotFound, new { error = new { code = "NOT_FOUND", message = "key u1 not found" } });
            }
            return JsonResp(HttpStatusCode.OK, new { database = "app", table = "users", key = "u1", value = val, lsn = 1, updated_at = "2026-12-01T00:00:00Z" });
        }
        if (path == "/api/v1/databases/app/tables/users/records/u1" && request.Method == HttpMethod.Put)
        {
            using var doc = JsonDocument.Parse(body);
            _store["u1"] = doc.RootElement.GetProperty("value").Clone();
            return JsonResp(HttpStatusCode.OK, new { database = "app", table = "users", key = "u1", value = _store["u1"], lsn = 2, updated_at = "2026-12-01T00:00:01Z" });
        }
        if (path == "/api/v1/databases/app/tables/users/records/u1" && request.Method == HttpMethod.Delete)
        {
            _store.Remove("u1");
            return JsonResp(HttpStatusCode.OK, new { status = "deleted" });
        }
        if (path == "/api/v1/databases/app/query" && request.Method == HttpMethod.Post)
        {
            return JsonResp(HttpStatusCode.OK, new { columns = new[] { "id", "name" }, rows = new object[] { new object[] { 42, "Ada" } }, rows_affected = 1, duration_ms = 0.2 });
        }
        if (path == "/api/v1/prepared" && request.Method == HttpMethod.Post)
        {
            return JsonResp(HttpStatusCode.Created, new { id = "prep_cs_1", database = "app", sql = "SELECT id FROM users WHERE id = $1" });
        }
        if (path == "/api/v1/prepared/prep_cs_1/execute" && request.Method == HttpMethod.Post)
        {
            return JsonResp(HttpStatusCode.OK, new { columns = new[] { "id" }, rows = new object[] { new object[] { 77 } }, rows_affected = 1, duration_ms = 0.1 });
        }
        if (path == "/api/v1/prepared/prep_cs_1" && request.Method == HttpMethod.Delete)
        {
            return JsonResp(HttpStatusCode.OK, new { status = "closed" });
        }
        if (path == "/api/v1/replication/status" && request.Method == HttpMethod.Get)
        {
            return JsonResp(HttpStatusCode.OK, new { role = "primary", applied_lsn = 20, local_last_lsn = 20 });
        }
        if (path == "/api/v1/transactions" && request.Method == HttpMethod.Post)
        {
            return JsonResp(HttpStatusCode.Created, new { transaction_id = 3, isolation_level = "SERIALIZABLE", state = "ACTIVE" });
        }
        if (path == "/api/v1/transactions/3/commit" && request.Method == HttpMethod.Post)
        {
            return JsonResp(HttpStatusCode.OK, new { transaction_id = 3, isolation_level = "SERIALIZABLE", state = "COMMITTED" });
        }
        return JsonResp(HttpStatusCode.NotFound, new { error = new { code = "NOT_FOUND", message = "not found" } });
    }

    private static HttpResponseMessage JsonResp(HttpStatusCode status, object obj) =>
        new(status) { Content = new StringContent(JsonSerializer.Serialize(obj), Encoding.UTF8, "application/json") };
}

internal sealed class TimeoutHandler : HttpMessageHandler
{
    protected override async Task<HttpResponseMessage> SendAsync(HttpRequestMessage request, CancellationToken cancellationToken)
    {
        await Task.Delay(TimeSpan.FromSeconds(5), cancellationToken);
        return new HttpResponseMessage(HttpStatusCode.OK);
    }
}
