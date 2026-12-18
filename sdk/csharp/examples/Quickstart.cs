using QuickDB;

using var client = new QuickClient(new QuickClientConfig
{
    BaseUrl = "http://127.0.0.1:7070",
    Database = "shop",
});

var health = await client.HealthAsync();
Console.WriteLine($"QuickDB status: {health.Status} (LSN {health.LastLsn})");

await client.CreateDatabaseAsync("shop");
await client.QueryAsync("CREATE TABLE IF NOT EXISTS users (id INT PRIMARY KEY, name TEXT NOT NULL);");
var prep = await client.PrepareAsync("INSERT INTO users (id, name) VALUES ($1, $2);");
await client.ExecutePreparedAsync(prep.Id, [1, "Ada Lovelace"]);

var rows = await client.QueryAsync("SELECT id, name FROM users WHERE id = $1;", null, [1]);
Console.WriteLine($"Fetched rows: {rows.RowsAffected}");
