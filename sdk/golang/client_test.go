package quickdb_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/quickdb/quick-db/internal/engine"
	"github.com/quickdb/quick-db/internal/security"
	"github.com/quickdb/quick-db/internal/server"
	"github.com/quickdb/quick-db/pkg/config"
	quickdb "github.com/quickdb/quick-db/sdk/golang"
)

type handlerRoundTripper struct {
	h http.Handler
}

func (rt handlerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	req.RemoteAddr = "127.0.0.1:50000"
	rt.h.ServeHTTP(rec, req)
	return rec.Result(), nil
}

func TestGoSDKFullWorkflowAgainstServer(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.DataDir = t.TempDir()
	cfg.AuthEnabled = true

	eng, err := engine.Open(cfg)
	if err != nil {
		t.Fatalf("open engine: %v", err)
	}
	defer eng.Close()

	srv, err := server.New(cfg, eng, nil)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()
	srv.AuthManager().SetArgon2idParams(security.Argon2idParams{
		MemoryKB: 8 * 1024, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 32,
	})
	if _, err := srv.AuthManager().BootstrapAdmin("admin", "GoSDKSecret#1"); err != nil {
		t.Fatalf("bootstrap admin: %v", err)
	}

	client := quickdb.NewClient(quickdb.Config{
		BaseURL: "http://quickdb.local",
		Timeout: 5 * time.Second,
		HTTPClient: &http.Client{
			Transport: handlerRoundTripper{h: srv.Handler()},
			Timeout:   5 * time.Second,
		},
	})

	ctx := context.Background()

	// Health check
	health, err := client.Health(ctx)
	if err != nil || health.Status != "ok" {
		t.Fatalf("health failed: %+v err=%v", health, err)
	}

	// Authenticate
	login, err := client.Login(ctx, "admin", "GoSDKSecret#1")
	if err != nil || login.Token == "" {
		t.Fatalf("login failed: %+v err=%v", login, err)
	}

	// Database & KV CRUD
	if _, err := client.CreateDatabase(ctx, "sdk_go"); err != nil {
		t.Fatalf("create db: %v", err)
	}
	client.UseDatabase("sdk_go")

	if _, err := client.CreateTable(ctx, "kv_items"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := client.Insert(ctx, "kv_items", "k1", map[string]any{"count": 1}); err != nil {
		t.Fatalf("insert k1: %v", err)
	}
	if _, err := client.Update(ctx, "kv_items", "k1", map[string]any{"count": 2}); err != nil {
		t.Fatalf("update k1: %v", err)
	}
	rec, err := client.Get(ctx, "kv_items", "k1")
	if err != nil || string(rec.Value) != `{"count":2}` {
		t.Fatalf("get k1: %+v err=%v", rec, err)
	}
	if err := client.Delete(ctx, "kv_items", "k1"); err != nil {
		t.Fatalf("delete k1: %v", err)
	}
	if _, err := client.Get(ctx, "kv_items", "k1"); err == nil {
		t.Fatalf("expected error getting deleted key")
	} else {
		var apiErr *quickdb.APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != 404 {
			t.Fatalf("expected 404 APIError, got %v", err)
		}
	}

	// SQL Query & Transactions
	if _, err := client.Query(ctx, "CREATE TABLE orders (id INT PRIMARY KEY, total INT NOT NULL);"); err != nil {
		t.Fatalf("sql create table: %v", err)
	}
	txn, err := client.BeginTransaction(ctx, "SERIALIZABLE")
	if err != nil {
		t.Fatalf("begin txn: %v", err)
	}
	if _, err := txn.Query(ctx, "INSERT INTO orders (id, total) VALUES (1, 150);"); err != nil {
		t.Fatalf("txn insert: %v", err)
	}
	if err := txn.Commit(ctx); err != nil {
		t.Fatalf("txn commit: %v", err)
	}

	sel, err := client.Query(ctx, "SELECT id, total FROM orders WHERE id = 1;")
	if err != nil || len(sel.Rows) != 1 || sel.Rows[0][1] != float64(150) {
		t.Fatalf("unexpected select result: %+v err=%v", sel, err)
	}

	// Prepared statement & replication status check
	ps, err := client.PrepareSQL(ctx, "INSERT INTO orders (id, total) VALUES ($1, $2)")
	if err != nil || ps.ID == "" {
		t.Fatalf("prepare sql: %+v err=%v", ps, err)
	}
	if _, err := client.ExecutePrepared(ctx, ps.ID, 2, 325); err != nil {
		t.Fatalf("execute prepared: %v", err)
	}
	paramSel, err := client.QueryWithParams(ctx, "SELECT total FROM orders WHERE id = $1", 2)
	if err != nil || len(paramSel.Rows) != 1 || paramSel.Rows[0][0] != float64(325) {
		t.Fatalf("unexpected query with params result: %+v err=%v", paramSel, err)
	}
	if err := client.ClosePrepared(ctx, ps.ID); err != nil {
		t.Fatalf("close prepared: %v", err)
	}
	repStatus, err := client.ReplicationStatus(ctx)
	if err != nil || repStatus.Role == "" {
		t.Fatalf("replication status: %+v err=%v", repStatus, err)
	}
}
