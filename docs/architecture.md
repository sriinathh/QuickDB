# QuickDB Architecture (Phases 1–7)

## Core System Layers

1. **Storage Engine (`internal/storage`)**:
   - Database isolation via `<dataDir>/databases/<db>/` directories (`db.meta` + `<tableName>.sdb` + `<tableName>.schema.json`).
   - Binary `.sdb` files start with a 24-byte `QUICKDB1` header (`CreateLSN`) and append CRC32-checksummed active/tombstone frames with optional AES-256-GCM at-rest encryption (`flagEncryptedBit` + `ValueCipher`).
   - In-memory `keyDir` provides O(1) point lookups rebuilt cleanly on startup, `Compact`, and `VerifyIntegrity`.
2. **Buffer Pool (`internal/buffer`)**:
   - Thread-safe LRU cache with prefix invalidation and hit/miss/eviction metrics.
3. **Write-Ahead Log & Crash Recovery (`internal/wal`, `internal/recovery`)**:
   - Append-only `quickdb.wal` (`SWAL` v1/v2 frames with monotonic LSN, CRC32, and `TxnID`).
   - Two-pass startup recovery replays committed operations (`OpTxnCommit` or non-transactional ops) above `maxDDLLSN`/`tableMaxLSN` and discards aborted/uncommitted transactions.
4. **B+ Tree Indexing (`internal/indexing`)**:
   - Persistent `.idx` snapshots (`SIDX0001` with CRC32) for primary, unique, and secondary non-unique indexes supporting exact lookups and range scans.
5. **SQL Query Engine (`internal/schema`, `internal/query`)**:
   - Hand-written SQL lexer, recursive-descent AST parser, query planner (`IndexLookup`, `IndexRangeScan`, `SeqScan`, `EXPLAIN`), expression evaluator, and executor.
   - Supports DDL (`CREATE/DROP DATABASE|TABLE|INDEX`), DML (`INSERT`, `SELECT`, `UPDATE`, `DELETE`), `WHERE`, `INNER`/`LEFT JOIN`, `FOREIGN KEY` / `REFERENCES` integrity checks, `GROUP BY`, `HAVING`, `ORDER BY`, `LIMIT`/`OFFSET`, aggregates, and `$1..$N`/`?` prepared statements.
6. **ACID Transactions (`internal/transaction`)**:
   - Strict 2PL (`LockShared` / `LockExclusive`), `READ COMMITTED`, `REPEATABLE READ`, and `SERIALIZABLE` isolation levels, wait-for-graph deadlock detection, and private write-set staging with atomic WAL commit.
7. **Security, QuickDB Cloud & Enterprise HA (`internal/security`, `internal/auth`, `internal/cloud`, `internal/replication`, `internal/server`)**:
   - Argon2id password hashing, HMAC-SHA256 bearer tokens, `quickdb_live_*` SHA-256 API keys, per-IP rate limiting, structured audit logs, and optional TLS + AES-256-GCM storage encryption.
   - Multi-tenant organization control plane (`internal/cloud`) with quota & billing isolation.
   - Primary-replica asynchronous WAL streaming (`/api/v1/replication/wal`), read-only replica write blocking (`403 READ_ONLY_REPLICA`), heartbeat tracking, and `POST /api/v1/replication/promote` failover.
8. **Native Binary Wire Protocol (`internal/wire`) & 6 Official SDKs (`sdk/`)**:
   - Length-prefixed TCP wire protocol (`SWP1`, 10-byte header + opcode dispatch for `PING`, `HEALTH`, `AUTH`, `USE_DB`, `QUERY`, `PREPARE`, `EXEC_PREPARED`, `KV_GET`, `KV_PUT`, `KV_DELETE`), enabled optionally via `-wire-port` / `QUICKDB_WIRE_PORT`.
   - Zero-dependency official SDKs for Go (`sdk/golang`), Node.js/TypeScript (`sdk/nodejs`), Python (`sdk/python`), Java 17 (`sdk/java`), C#/.NET 9 (`sdk/csharp`), and PHP 8.1+ (`sdk/php`).
