package integration_test

import (
	"context"
	"net"
	"testing"

	"github.com/quickdb/quick-db/internal/engine"
	"github.com/quickdb/quick-db/internal/server"
	"github.com/quickdb/quick-db/internal/wire"
	"github.com/quickdb/quick-db/pkg/config"
	qdberr "github.com/quickdb/quick-db/pkg/errors"
)

func TestNativeBinaryWireProtocolEndToEnd(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.DataDir = t.TempDir()
	cfg.SyncOnWrite = false
	cfg.AuthEnabled = true

	eng, err := engine.Open(cfg)
	if err != nil {
		t.Fatalf("open engine: %v", err)
	}
	srv, err := server.New(cfg, eng, nil)
	if err != nil {
		_ = eng.Close()
		t.Fatalf("new server: %v", err)
	}
	t.Cleanup(func() {
		_ = srv.Shutdown(context.Background())
		_ = eng.Close()
	})

	if _, err := srv.AuthManager().BootstrapAdmin("wireadmin", "WireSecret#1"); err != nil {
		t.Fatalf("bootstrap admin: %v", err)
	}

	serverConn, clientConn := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go srv.ServeWireConn(ctx, serverConn)

	client := wire.NewClient(clientConn)
	defer func() { _ = client.Close() }()

	if err := client.Ping(); err != nil {
		t.Fatalf("wire ping: %v", err)
	}

	// Unauthenticated query must be rejected when AuthEnabled=true.
	if _, err := client.Query("SHOW DATABASES;"); qdberr.CodeOf(err) != qdberr.CodeUnauthorized {
		t.Fatalf("expected unauthorized error before auth, got %v", err)
	}

	if err := client.AuthWithPassword("wireadmin", "WireSecret#1"); err != nil {
		t.Fatalf("wire auth: %v", err)
	}

	if _, err := client.Query("CREATE DATABASE wiredb;"); err != nil {
		t.Fatalf("wire create db: %v", err)
	}
	if err := client.UseDatabase("wiredb"); err != nil {
		t.Fatalf("wire use db: %v", err)
	}
	if _, err := client.Query("CREATE TABLE metrics (id INT PRIMARY KEY, name TEXT NOT NULL);"); err != nil {
		t.Fatalf("wire create table: %v", err)
	}

	prep, err := client.Prepare("INSERT INTO metrics (id, name) VALUES ($1, $2)")
	if err != nil || prep.ID == "" {
		t.Fatalf("wire prepare: %v", err)
	}
	if _, err := client.ExecutePrepared(prep.ID, 1, "latency_ms"); err != nil {
		t.Fatalf("wire exec prepared: %v", err)
	}

	res, err := client.Query("SELECT id, name FROM metrics WHERE id = $1", 1)
	if err != nil || len(res.Rows) != 1 || res.Rows[0][1] != "latency_ms" {
		t.Fatalf("unexpected wire select result: %+v err=%v", res, err)
	}

	// Verify binary KV operations over wire protocol too.
	if err := eng.CreateTable("wiredb", "kv"); err != nil {
		t.Fatalf("create kv table: %v", err)
	}
	if _, err := client.KVPut("kv", "node1", map[string]any{"healthy": true}); err != nil {
		t.Fatalf("wire kv put: %v", err)
	}
	got, err := client.KVGet("kv", "node1")
	if err != nil || string(got.Value) != `{"healthy":true}` {
		t.Fatalf("unexpected wire kv get: %+v err=%v", got, err)
	}
	if err := client.KVDelete("kv", "node1"); err != nil {
		t.Fatalf("wire kv delete: %v", err)
	}
	if _, err := client.KVGet("kv", "node1"); qdberr.CodeOf(err) != qdberr.CodeNotFound {
		t.Fatalf("expected NOT_FOUND after delete, got %v", err)
	}
}
