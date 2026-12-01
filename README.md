# SONA DB — Universal Database Management System

**Tagline:** *One Database. Every Language. Infinite Possibilities.*

SONA DB is an independent database management system engineered in Go with its own persistent disk storage engine, Write-Ahead Logging (WAL), buffer pool, crash recovery, and HTTP/JSON server.

---

## Current Status: Phase 7 — Enterprise Engine, Replication & HA

### Implemented in Phases 1–7
- **Core Storage Engine (`internal/storage`)**:
  - Custom binary `.sdb` table files (`SONADB01` header + CRC32-checksummed record frames with active/tombstone flags).
  - Persistent database catalog (`catalog.meta`), per-database metadata (`db.meta`), and SQL table schemas (`<table>.schema.json`).
  - Safe identifier validation (`[a-zA-Z0-9_-]`, 1–64 chars) and key bounds enforcement.
  - O(1) in-memory key directory rebuilt deterministically on startup, table `Compact`, and `VerifyIntegrity`.
- **Write-Ahead Logging & Crash Recovery (`internal/wal`, `internal/recovery`)**:
  - Append-only binary `sona.wal` (v2 `SWAL` header + CRC32-checksummed frames with monotonic LSNs & `TxnID`, backward-compatible with v1 logs).
  - Two-pass crash recovery replaying committed transactions (`OpTxnCommit`) and ignoring uncommitted transactions.
- **Transaction Manager (`internal/transaction`)**:
  - Strict Two-Phase Locking (`LockShared` / `LockExclusive`), `READ COMMITTED`, `REPEATABLE READ`, and `SERIALIZABLE` isolation levels.
  - Wait-for-graph cycle detection (`ErrDeadlock`) + configurable lock timeouts.
  - Private transaction write-set staging with atomic WAL batch commit (`BeginTxn`, `CommitTxn`, `RollbackTxn`, `ExecuteSQLInTxn`).
- **Buffer Pool (`internal/buffer`)**:
  - Thread-safe LRU record cache with hit/miss/eviction metrics and prefix invalidation.
- **B+ Tree Indexing Engine (`internal/indexing`)**:
  - Thread-safe B+ Tree supporting primary, unique, and secondary non-unique indexes with splits, rebalancing deletions, exact lookups, and leaf-linked range scans.
  - Persistent binary `.idx` index snapshots (`SIDX0001` with CRC32) and automatic rebuild from `.sdb` records if missing or stale after crash recovery.
- **SQL Query Engine (`internal/schema`, `internal/query`)**:
  - Hand-written SQL lexer, recursive-descent AST parser, query planner (`IndexLookup`, `IndexRangeScan`, `SeqScan`, `EXPLAIN`), expression evaluator, and executor.
- **Security, RBAC, Auth & Hardened HTTP Server (`internal/security`, `internal/auth`, `internal/server`)**:
  - Argon2id password hashing (`golang.org/x/crypto/argon2`), HMAC-SHA256 bearer tokens, `sona_live_*` SHA-256 API keys.
  - RBAC roles (`admin`, `developer`, `readonly`) and per-database tenant isolation.
  - Per-IP token-bucket rate limiting (`429 Too Many Requests`), JSON audit logging (`logs/audit.log`), and optional TLS (`-tls-cert` / `-tls-key`).
  - Transaction REST endpoints (`/api/v1/transactions*`) and Auth/User/API-Key endpoints (`/api/v1/auth/*`, `/api/v1/users*`, `/api/v1/api-keys*`).
- **Official Multi-Language SDKs (`sdk/`)**:
  - **Go (`sdk/golang`)**: `sonadb.NewClient`, auth, database selection, KV CRUD, parameterized SQL, prepared statements, replication status, and transactions.
  - **Node.js / TypeScript (`sdk/nodejs`)**: zero-dependency TypeScript ESM client (`SonaClient`, `SonaTransaction`, `SonaError`, `SonaTimeoutError`).
  - **Python (`sdk/python`)**: zero-dependency Python 3.10+ package (`sonadb`, `SonaClient`, `SonaTransaction` context manager).
  - **Java (`sdk/java`)**: zero-dependency Java 17 Maven/Gradle library (`dev.sonadb.SonaClient`, `SonaTransaction`, `SonaException`).
  - **C# / .NET (`sdk/csharp`)**: zero-dependency .NET 9 async client (`SonaDB.SonaClient`, `SonaTransaction`, `SonaException`).
  - **PHP (`sdk/php`)**: zero-dependency PHP 8.1+ client (`SonaDB\SonaClient`, `SonaTransaction`, `SonaException`).
- **Native Binary Wire Protocol (`internal/wire`)**:
  - Length-prefixed `SWP1` binary TCP protocol supporting authenticated SQL, prepared statements, and KV RPCs alongside HTTP/JSON (`-wire-port` / `SONA_WIRE_PORT`).
- **SONA Studio Dashboard (`dashboard/`)**:
  - React, TypeScript, Vite, Tailwind CSS, Lucide icons, and Recharts web console with light & dark themes.
  - All 16 views backed by live SONA DB server APIs including monitoring, storage usage, query history, RBAC/API keys, and checkpoint `.tar.gz` backup & restore.
- **SONA Cloud & Multi-Tenancy (`internal/cloud`, `dashboard/src/views/CloudView.tsx`)**:
  - Cleanly separated multi-tenant organization control plane (`free`, `pro`, `enterprise` plans), self-service registration (`/api/v1/cloud/register`), per-organization database isolation, `MaxDatabases` & `StorageQuotaBytes` enforcement, metered query counting, and usage-based billing invoices.
- **Containers & CI/CD (`Dockerfile`, `docker-compose.yml`, `.github/workflows/ci.yml`)**:
  - Multi-stage container builds for `sona-server` + `sona-studio` (Nginx API proxy) and GitHub Actions CI covering Go engine/SDKs, Node.js, Python, Java, and SONA Studio.
- **Enterprise Capabilities (`internal/security/encryption.go`, `internal/query/join_fk.go`, `internal/replication`)**:
  - **AES-256-GCM Encryption at Rest**: Optional storage record encryption (`-encrypt-at-rest` / `SONA_ENCRYPTION_AT_REST`, custom 64-char hex key via `-encryption-key` / `SONA_ENCRYPTION_KEY`, or auto-managed `security/master.key`).
  - **SQL `JOIN`s, `FOREIGN KEY`s & Prepared Statements**: `INNER JOIN` and `LEFT [OUTER] JOIN` query execution, `REFERENCES` / `FOREIGN KEY` referential integrity checks on `INSERT`/`UPDATE`/`DELETE`, and `$1`/`?` positional prepared statements (`/api/v1/prepared*` and `/api/v1/query`).
  - **Primary-Replica WAL Replication & HA**: Continuous asynchronous WAL streaming from primary to read-only replicas (`-role=primary|replica`, `-primary-url`), strict `403 READ_ONLY_REPLICA` enforcement on replica writes, heartbeat tracking, and zero-downtime `POST /api/v1/replication/promote` failover.

---

## Repository Structure (Phase 3)

```text
SONADB/
├── cmd/
│   ├── sona-server/        # Standalone SONA DB server entrypoint (default port 7070)
│   └── sona-cli/           # CLI client for interacting with sona-server
├── internal/
│   ├── auth/               # Users, RBAC roles, API key lifecycle, database isolation
│   ├── buffer/             # Thread-safe LRU record buffer pool
│   ├── engine/             # Core DB engine coordinating WAL, storage, buffer, recovery, SQL, txns & indexes
│   ├── indexing/           # Persistent B+ Tree primary & secondary indexing engine
│   ├── query/              # SQL lexer, AST parser, query planner, evaluator, and executor
│   ├── recovery/           # Two-pass WAL replay and checkpoint manager
│   ├── schema/             # Typed SQL values, column constraints, and row encoding
│   ├── security/           # Argon2id password hashing, HMAC tokens, API keys, rate limiter, audit log
│   ├── server/             # Hardened HTTP/TLS REST API server and middleware
│   ├── storage/            # Custom binary .sdb disk storage engine and catalog
│   ├── transaction/        # 2PL lock manager, deadlock detection, and ACID transaction coordinator
│   └── wal/                # Checksummed Write-Ahead Log (v1 & v2 transactional frames)
├── pkg/
│   ├── config/             # Runtime configuration and validation
│   ├── errors/             # Structured error types and codes
│   └── protocol/           # HTTP API v1 request/response schemas
├── docs/
│   └── architecture.md     # Storage, recovery, and indexing design notes
├── tests/
│   ├── unit/               # Unit tests for buffer, WAL, B+ Tree, SQL, security/auth, txns, and engine
│   ├── integration/        # End-to-end HTTP server, auth/isolation, txn & restart tests
│   ├── recovery/           # Crash recovery, uncommitted txn ignore & index rebuild tests
│   └── benchmarks/         # Storage, KV, and SQL indexed lookup benchmarks
├── go.mod
├── Makefile
└── README.md
```

---

## Running & Testing

### Prerequisites
- Go 1.22+ (tested with Go 1.26.5)

### Build Binaries
```bash
go build ./cmd/sona-server
go build ./cmd/sona-cli
```

### Start SONA DB Server (Default Port 7070)
```bash
go run ./cmd/sona-server -data-dir ./data -port 7070
```

Environment variables supported:
- `SONA_HOST` (default `127.0.0.1`)
- `SONA_PORT` (default `7070`)
- `SONA_DATA_DIR` (default `./data`)
- `SONA_ENCRYPTION_AT_REST` (`true`/`1` to enable AES-256-GCM at-rest encryption)
- `SONA_ENCRYPTION_KEY` (64-char hex AES-256 master key)
- `SONA_NODE_ROLE` (`standalone`, `primary`, or `replica`)
- `SONA_PRIMARY_URL` (primary node base URL when running as a replica)

### Quick CLI Walkthrough
```bash
# Check server health
go run ./cmd/sona-cli health

# Create a database and table
go run ./cmd/sona-cli db-create app
go run ./cmd/sona-cli table-create app users

# CRUD operations
go run ./cmd/sona-cli insert app users user-1 '{"name":"Ada","role":"admin"}'
go run ./cmd/sona-cli get app users user-1
go run ./cmd/sona-cli update app users user-1 '{"name":"Ada Lovelace","role":"owner"}'
go run ./cmd/sona-cli scan app users
go run ./cmd/sona-cli delete app users user-1

# Admin & SQL operations
go run ./cmd/sona-cli sql "CREATE DATABASE shop;"
go run ./cmd/sona-cli sql shop "CREATE TABLE users (id INT PRIMARY KEY, email TEXT UNIQUE, name TEXT NOT NULL);"
go run ./cmd/sona-cli sql shop "INSERT INTO users (id, email, name) VALUES (1, 'ada@sona.dev', 'Ada');"
go run ./cmd/sona-cli sql shop "SELECT id, name FROM users WHERE id = 1;"
go run ./cmd/sona-cli index-list shop users
go run ./cmd/sona-cli integrity
go run ./cmd/sona-cli checkpoint
```

### Run Automated Tests
```bash
# Run all unit, recovery, and integration tests
go test -v ./tests/...

# Run benchmarks
go test -bench=. -benchmem ./tests/benchmarks/...
```

---

## Architecture Milestone Complete (Phases 1–7)
SONA DB now delivers an end-to-end independent DBMS stack from custom disk storage, WAL, B+ Tree indexes, ACID transactions, SQL joins/FKs/prepared statements, multi-language SDKs, SONA Studio web console, multi-tenant SONA Cloud, encryption at rest, and primary-replica high availability.
