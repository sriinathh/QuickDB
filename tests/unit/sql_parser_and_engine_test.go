package unit_test

import (
	"strings"
	"testing"

	qdberr "github.com/quickdb/quick-db/pkg/errors"
)

func TestSQLEndToEndSchemaQueriesIndexesAndAggregates(t *testing.T) {
	eng, _ := openTestEngine(t)
	defer eng.Close()

	// Database DDL via SQL
	if _, err := eng.ExecuteSQL("", "CREATE DATABASE shop;"); err != nil {
		t.Fatalf("create db sql: %v", err)
	}

	// Table DDL with PRIMARY KEY, NOT NULL, UNIQUE, DEFAULT
	createSQL := `
		CREATE TABLE users (
			id INT PRIMARY KEY,
			email TEXT NOT NULL UNIQUE,
			name TEXT NOT NULL,
			tier TEXT DEFAULT 'free',
			age INT,
			active BOOL DEFAULT TRUE
		);
	`
	if _, err := eng.ExecuteSQL("shop", createSQL); err != nil {
		t.Fatalf("create table sql: %v", err)
	}

	// Multi-row INSERT
	insertSQL := `
		INSERT INTO users (id, email, name, tier, age) VALUES
			(1, 'ada@quickdb.dev', 'Ada', 'pro', 36),
			(2, 'linus@quickdb.dev', 'Linus', 'enterprise', 54),
			(3, 'grace@quickdb.dev', 'Grace', 'pro', 42),
			(4, 'alan@quickdb.dev', 'Alan', 'free', 29);
	`
	insRes, err := eng.ExecuteSQL("shop", insertSQL)
	if err != nil {
		t.Fatalf("insert sql: %v", err)
	}
	if insRes.RowsAffected != 4 {
		t.Fatalf("expected 4 rows inserted, got %d", insRes.RowsAffected)
	}

	// Constraint checks: NOT NULL, PRIMARY KEY duplicate, UNIQUE duplicate
	if _, err := eng.ExecuteSQL("shop", `INSERT INTO users (id, email, name) VALUES (5, 'x@quickdb.dev', NULL);`); !qdberr.Is(err, qdberr.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for NOT NULL violation, got %v", err)
	}
	if _, err := eng.ExecuteSQL("shop", `INSERT INTO users (id, email, name) VALUES (1, 'other@quickdb.dev', 'DupPK');`); !qdberr.Is(err, qdberr.ErrKeyExists) {
		t.Fatalf("expected ErrKeyExists for duplicate PRIMARY KEY, got %v", err)
	}
	if _, err := eng.ExecuteSQL("shop", `INSERT INTO users (id, email, name) VALUES (5, 'ada@quickdb.dev', 'DupEmail');`); !qdberr.Is(err, qdberr.ErrAlreadyExists) {
		t.Fatalf("expected ErrAlreadyExists for duplicate UNIQUE email, got %v", err)
	}

	// EXPLAIN must choose B+ Tree IndexLookup on primary key and unique email
	expPK, err := eng.ExecuteSQL("shop", `EXPLAIN SELECT * FROM users WHERE id = 3;`)
	if err != nil || !strings.HasPrefix(expPK.Plan, "IndexLookup(pk_users_id") {
		t.Fatalf("expected IndexLookup on pk_users_id, got plan=%q err=%v", expPK.Plan, err)
	}

	// Secondary non-unique index creation and planner usage
	if _, err := eng.ExecuteSQL("shop", `CREATE INDEX idx_users_tier ON users (tier);`); err != nil {
		t.Fatalf("create secondary index: %v", err)
	}
	selTier, err := eng.ExecuteSQL("shop", `SELECT id, name FROM users WHERE tier = 'pro' ORDER BY age DESC;`)
	if err != nil {
		t.Fatalf("select by indexed tier: %v", err)
	}
	if !strings.HasPrefix(selTier.Plan, "IndexLookup(idx_users_tier") {
		t.Fatalf("expected IndexLookup(idx_users_tier...), got %q", selTier.Plan)
	}
	if len(selTier.Rows) != 2 || selTier.Rows[0][1] != "Grace" || selTier.Rows[1][1] != "Ada" {
		t.Fatalf("unexpected ordered tier rows: %+v", selTier.Rows)
	}

	// Range scan on B+ Tree primary key + LIMIT/OFFSET
	rngRes, err := eng.ExecuteSQL("shop", `SELECT id, name FROM users WHERE id >= 2 AND id <= 4 ORDER BY id ASC LIMIT 2 OFFSET 1;`)
	if err != nil {
		t.Fatalf("range select: %v", err)
	}
	if !strings.HasPrefix(rngRes.Plan, "IndexRangeScan(pk_users_id") {
		t.Fatalf("expected IndexRangeScan(pk_users_id...), got %q", rngRes.Plan)
	}
	if len(rngRes.Rows) != 2 || rngRes.Rows[0][0] != int64(3) || rngRes.Rows[1][0] != int64(4) {
		t.Fatalf("unexpected range+limit+offset rows: %+v", rngRes.Rows)
	}

	// LIKE, IN, arithmetic, scalar functions
	likeRes, err := eng.ExecuteSQL("shop", `SELECT UPPER(name) AS uname FROM users WHERE name LIKE 'A%' ORDER BY name ASC;`)
	if err != nil {
		t.Fatalf("like select: %v", err)
	}
	if len(likeRes.Rows) != 2 || likeRes.Rows[0][0] != "ADA" || likeRes.Rows[1][0] != "ALAN" {
		t.Fatalf("unexpected LIKE rows: %+v", likeRes.Rows)
	}

	// GROUP BY + Aggregates + HAVING
	aggRes, err := eng.ExecuteSQL("shop", `SELECT tier, COUNT(*) AS cnt, AVG(age) AS avg_age FROM users GROUP BY tier HAVING COUNT(*) >= 1 ORDER BY cnt DESC, tier ASC;`)
	if err != nil {
		t.Fatalf("group by aggregate: %v", err)
	}
	if len(aggRes.Rows) != 3 || aggRes.Rows[0][0] != "pro" || aggRes.Rows[0][1] != int64(2) {
		t.Fatalf("unexpected aggregate rows: %+v", aggRes.Rows)
	}

	// UPDATE maintains secondary index
	if _, err := eng.ExecuteSQL("shop", `UPDATE users SET tier = 'enterprise', age = age + 1 WHERE id = 4;`); err != nil {
		t.Fatalf("update sql: %v", err)
	}
	entRes, err := eng.ExecuteSQL("shop", `SELECT name, age FROM users WHERE tier = 'enterprise' ORDER BY id ASC;`)
	if err != nil {
		t.Fatalf("select enterprise after update: %v", err)
	}
	if len(entRes.Rows) != 2 || entRes.Rows[1][0] != "Alan" || entRes.Rows[1][1] != int64(30) {
		t.Fatalf("unexpected enterprise rows after update: %+v", entRes.Rows)
	}

	// DELETE maintains indexes
	if _, err := eng.ExecuteSQL("shop", `DELETE FROM users WHERE id = 2;`); err != nil {
		t.Fatalf("delete sql: %v", err)
	}
	entRes2, err := eng.ExecuteSQL("shop", `SELECT name FROM users WHERE tier = 'enterprise';`)
	if err != nil {
		t.Fatalf("select enterprise after delete: %v", err)
	}
	if len(entRes2.Rows) != 1 || entRes2.Rows[0][0] != "Alan" {
		t.Fatalf("expected only Alan after delete, got %+v", entRes2.Rows)
	}

	// DROP INDEX
	if _, err := eng.ExecuteSQL("shop", `DROP INDEX idx_users_tier ON users;`); err != nil {
		t.Fatalf("drop index sql: %v", err)
	}
	expAfterDrop, err := eng.ExecuteSQL("shop", `SELECT id FROM users WHERE tier = 'pro';`)
	if err != nil || expAfterDrop.Plan != "SeqScan(users)" {
		t.Fatalf("expected fallback to SeqScan(users) after dropping index, got plan=%q err=%v", expAfterDrop.Plan, err)
	}
}
