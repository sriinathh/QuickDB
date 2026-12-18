# QuickDB C# (.NET) SDK

Zero-dependency official .NET client for QuickDB.

## Usage
```csharp
using QuickDB;

using var client = new QuickClient(new QuickClientConfig
{
    BaseUrl = "http://127.0.0.1:7070",
    Database = "shop",
});

var prep = await client.PrepareAsync("SELECT id, name FROM users WHERE id = $1");
var res = await client.ExecutePreparedAsync(prep.Id, [1]);
```

## Run Tests
```bash
dotnet run --project sdk/csharp/tests/QuickClientTests.csproj
```
