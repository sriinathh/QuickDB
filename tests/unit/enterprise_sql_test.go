package unit_test

import (
	"testing"

	"github.com/quickdb/quick-db/internal/engine"
	"github.com/quickdb/quick-db/pkg/config"
)

func openEnterpriseSQLTestEngine(t *testing.T) *engine.Engine {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.DataDir = t.TempDir()
	cfg.SyncOnWrite = false
	eng, err := engine.Open(cfg)
	if err != nil {
		t.Fatalf("open engine: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	if err := eng.CreateDatabase("shop"); err != nil {
		t.Fatalf("create db: %v", err)
	}
	return eng
}

func TestSQLJoinsAndForeignKeys(t *testing.T) {
	eng := openEnterpriseSQLTestEngine(t)

	if _, err := eng.ExecuteSQL("shop", `CREATE TABLE users (id INT PRIMARY KEY, name TEXT NOT NULL)`); err != nil {
		t.Fatalf("create users: %v", err)
	}
	if _, err := eng.ExecuteSQL("shop", `CREATE TABLE orders (id INT PRIMARY KEY, user_id INT REFERENCES users(id), total INT NOT NULL)`); err != nil {
		t.Fatalf("create orders: %v", err)
	}

	if _, err := eng.ExecuteSQL("shop", `INSERT INTO users (id, name) VALUES (1, 'Alice'), (2, 'Bob'), (3, 'Charlie')`); err != nil {
		t.Fatalf("insert users: %v", err)
	}
	if _, err := eng.ExecuteSQL("shop", `INSERT INTO orders (id, user_id, total) VALUES (10, 1, 100), (11, 1, 50), (12, 2, 200)`); err != nil {
		t.Fatalf("insert orders: %v", err)
	}

	// Foreign key violation on INSERT.
	if _, err := eng.ExecuteSQL("shop", `INSERT INTO orders (id, user_id, total) VALUES (13, 999, 75)`); err == nil {
		t.Fatalf("expected foreign key violation when referencing missing user_id=999")
	}

	// INNER JOIN.
	innerRes, err := eng.ExecuteSQL("shop", `SELECT u.name, o.total FROM users u INNER JOIN orders o ON u.id = o.user_id ORDER BY o.id ASC`)
	if err != nil {
		t.Fatalf("inner join: %v", err)
	}
	if len(innerRes.Rows) != 3 {
		t.Fatalf("expected 3 inner join rows, got %d (%+v)", len(innerRes.Rows), innerRes.Rows)
	}
	if innerRes.Rows[0][0] != "Alice" || innerRes.Rows[0][1] != int64(100) {
		t.Fatalf("unexpected first inner join row: %+v", innerRes.Rows[0])
	}

	// LEFT JOIN preserves Charlie with nil order total.
	leftRes, err := eng.ExecuteSQL("shop", `SELECT u.name, o.total FROM users u LEFT JOIN orders o ON u.id = o.user_id ORDER BY u.id ASC, o.id ASC`)
	if err != nil {
		t.Fatalf("left join: %v", err)
	}
	if len(leftRes.Rows) != 4 {
		t.Fatalf("expected 4 left join rows, got %d (%+v)", len(leftRes.Rows), leftRes.Rows)
	}
	last := leftRes.Rows[3]
	if last[0] != "Charlie" || last[1] != nil {
		t.Fatalf("expected Charlie with NULL total in LEFT JOIN, got %+v", last)
	}

	// Aggregate GROUP BY over JOIN.
	aggRes, err := eng.ExecuteSQL("shop", `SELECT u.name, SUM(o.total) AS spent FROM users u INNER JOIN orders o ON u.id = o.user_id GROUP BY u.name ORDER BY u.name ASC`)
	if err != nil {
		t.Fatalf("grouped join: %v", err)
	}
	if len(aggRes.Rows) != 2 || aggRes.Rows[0][0] != "Alice" || aggRes.Rows[0][1] != int64(150) {
		t.Fatalf("unexpected grouped join rows: %+v", aggRes.Rows)
	}

	// Foreign key prevents deleting referenced parent row Alice.
	if _, err := eng.ExecuteSQL("shop", `DELETE FROM users WHERE id = 1`); err == nil {
		t.Fatalf("expected foreign key violation when deleting parent user referenced by orders")
	}

	// Deleting Charlie (no referencing orders) succeeds.
	if _, err := eng.ExecuteSQL("shop", `DELETE FROM users WHERE id = 3`); err != nil {
		t.Fatalf("delete unreferenced user failed: %v", err)
	}

	// Delete Alice's orders then delete Alice.
	if _, err := eng.ExecuteSQL("shop", `DELETE FROM orders WHERE user_id = 1`); err != nil {
		t.Fatalf("delete child orders: %v", err)
	}
	if _, err := eng.ExecuteSQL("shop", `DELETE FROM users WHERE id = 1`); err != nil {
		t.Fatalf("delete parent after clearing children: %v", err)
	}
}

func TestPreparedStatements(t *testing.T) {
	eng := openEnterpriseSQLTestEngine(t)

	if _, err := eng.ExecuteSQL("shop", `CREATE TABLE users (id INT PRIMARY KEY, name TEXT NOT NULL)`); err != nil {
		t.Fatalf("create users: %v", err)
	}

	insPrep, err := eng.PrepareSQL("shop", `INSERT INTO users (id, name) VALUES ($1, $2)`)
	if err != nil {
		t.Fatalf("prepare insert: %v", err)
	}
	if _, err := eng.ExecutePrepared(insPrep.ID, []any{10, "Dana"}); err != nil {
		t.Fatalf("exec prepared insert 1: %v", err)
	}
	if _, err := eng.ExecutePrepared(insPrep.ID, []any{11, "Eli"}); err != nil {
		t.Fatalf("exec prepared insert 2: %v", err)
	}

	// Positional ? syntax.
	selPrep, err := eng.PrepareSQL("shop", `SELECT id, name FROM users WHERE id = ?`)
	if err != nil {
		t.Fatalf("prepare select: %v", err)
	}
	selRes, err := eng.ExecutePrepared(selPrep.ID, []any{10})
	if err != nil {
		t.Fatalf("exec prepared select: %v", err)
	}
	if len(selRes.Rows) != 1 || selRes.Rows[0][1] != "Dana" {
		t.Fatalf("unexpected prepared select result: %+v", selRes.Rows)
	}

	// Parameterized direct SQL update.
	if _, err := eng.ExecuteSQLWithParams("shop", `UPDATE users SET name = $1 WHERE id = $2`, []any{"Dana Updated", 10}); err != nil {
		t.Fatalf("exec parameterized update: %v", err)
	}
	selRes2, err := eng.ExecutePrepared(selPrep.ID, []any{10})
	if err != nil {
		t.Fatalf("re-exec prepared select: %v", err)
	}
	if len(selRes2.Rows) != 1 || selRes2.Rows[0][1] != "Dana Updated" {
		t.Fatalf("expected updated name, got %+v", selRes2.Rows)
	}

	// Missing parameter errors cleanly.
	if _, err := eng.ExecutePrepared(selPrep.ID, nil); err == nil {
		t.Fatalf("expected error when executing prepared statement without required params")
	}

	if err := eng.ClosePrepared(selPrep.ID); err != nil {
		t.Fatalf("close prepared: %v", err)
	}
	if _, ok := eng.GetPrepared(selPrep.ID); ok {
		t.Fatalf("expected prepared statement to be removed after close")
	}
}
