# QuickDB Official Go SDK

## Installation

```bash
go get github.com/quickdb/quick-db/sdk/golang
```

## Quick Start

```go
client := quickdb.NewClient(quickdb.Config{
    BaseURL:  "http://127.0.0.1:7070",
    Database: "app",
    APIKey:   "quickdb_live_...",
    Timeout:  10 * time.Second,
})

res, err := client.Query(ctx, "SELECT id, name FROM users WHERE id = 1;")
```

## Features
- Token (`Login` / `SetToken`) and API Key (`SetAPIKey`) authentication
- Database selection (`UseDatabase`)
- KV CRUD (`Insert`, `Get`, `Update`, `Delete`, `Scan`)
- SQL execution (`Query`)
- ACID transactions (`BeginTransaction`, `txn.Query`, `txn.Commit`, `txn.Rollback`)
- Structured `APIError` with HTTP status and QuickDB error code
