# SONA DB Official Go SDK

## Installation

```bash
go get github.com/sonadb/sona-db/sdk/golang
```

## Quick Start

```go
client := sonadb.NewClient(sonadb.Config{
    BaseURL:  "http://127.0.0.1:7070",
    Database: "app",
    APIKey:   "sona_live_...",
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
- Structured `APIError` with HTTP status and SONA DB error code
