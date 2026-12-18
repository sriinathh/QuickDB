package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/quickdb/quick-db/internal/engine"
	"github.com/quickdb/quick-db/internal/server"
	"github.com/quickdb/quick-db/pkg/config"
	"github.com/quickdb/quick-db/pkg/protocol"
)

// handlerTransport routes http.Client requests directly through an http.Handler
// so full HTTP/JSON integration tests run deterministically in restricted sandboxes.
type handlerTransport struct {
	handler http.Handler
}

func (ht handlerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	ht.handler.ServeHTTP(rec, req)
	return rec.Result(), nil
}

func newHandlerClient(h http.Handler) *http.Client {
	return &http.Client{
		Transport: handlerTransport{handler: h},
		Timeout:   5 * time.Second,
	}
}

func doJSON(t *testing.T, client *http.Client, method, url string, body any, dst any) int {
	t.Helper()
	var reqBody io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reqBody = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, reqBody)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("http %s %s: %v", method, url, err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	if dst != nil {
		if err := json.Unmarshal(respBytes, dst); err != nil {
			t.Fatalf("unmarshal %s %s response (%s): %v", method, url, string(respBytes), err)
		}
	}
	return resp.StatusCode
}

func openServerInstance(t *testing.T, dataDir string) (*engine.Engine, *server.Server) {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.DataDir = dataDir
	cfg.Host = "127.0.0.1"
	cfg.Port = 0

	eng, err := engine.Open(cfg)
	if err != nil {
		t.Fatalf("open engine: %v", err)
	}
	srv, err := server.New(cfg, eng, nil)
	if err != nil {
		_ = eng.Close()
		t.Fatalf("new server: %v", err)
	}
	return eng, srv
}

func TestServerTCPBootstrapAndGracefulShutdown(t *testing.T) {
	eng, srv := openServerInstance(t, t.TempDir())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		_ = eng.Close()
	})

	if err := srv.Start(); err != nil {
		t.Fatalf("start tcp server: %v", err)
	}
	if srv.Addr() == "" {
		t.Fatalf("expected non-empty bound address")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		t.Fatalf("graceful shutdown: %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("engine close: %v", err)
	}
}

func TestServerCRUDAndRestartPersistence(t *testing.T) {
	dataDir := t.TempDir()
	const baseURL = "http://quickdb.local"

	// Phase A: Boot first server instance and execute full CRUD via HTTP REST API.
	eng1, srv1 := openServerInstance(t, dataDir)
	closed1 := false
	t.Cleanup(func() {
		if !closed1 {
			_ = eng1.Close()
		}
	})
	client1 := newHandlerClient(srv1.Handler())

	var health protocol.HealthResponse
	if code := doJSON(t, client1, http.MethodGet, baseURL+"/healthz", nil, &health); code != http.StatusOK {
		t.Fatalf("expected 200 healthz, got %d", code)
	}
	if health.Status != "ok" {
		t.Fatalf("unexpected health status: %+v", health)
	}

	if code := doJSON(t, client1, http.MethodPost, baseURL+"/api/v1/databases", protocol.CreateDatabaseRequest{Name: "quickdb_app"}, nil); code != http.StatusCreated {
		t.Fatalf("expected 201 create database, got %d", code)
	}
	if code := doJSON(t, client1, http.MethodPost, baseURL+"/api/v1/databases/quickdb_app/tables", protocol.CreateTableRequest{Name: "accounts"}, nil); code != http.StatusCreated {
		t.Fatalf("expected 201 create table, got %d", code)
	}

	var rec1 protocol.RecordResponse
	if code := doJSON(t, client1, http.MethodPost, baseURL+"/api/v1/databases/quickdb_app/tables/accounts/records", map[string]any{
		"key":   "acct-1",
		"value": map[string]any{"owner": "Alice", "balance": 500},
	}, &rec1); code != http.StatusCreated {
		t.Fatalf("expected 201 insert acct-1, got %d", code)
	}

	if code := doJSON(t, client1, http.MethodPost, baseURL+"/api/v1/databases/quickdb_app/tables/accounts/records", map[string]any{
		"key":   "acct-2",
		"value": map[string]any{"owner": "Bob", "balance": 300},
	}, nil); code != http.StatusCreated {
		t.Fatalf("expected 201 insert acct-2, got %d", code)
	}

	// Duplicate insert must fail with 409 Conflict.
	if code := doJSON(t, client1, http.MethodPost, baseURL+"/api/v1/databases/quickdb_app/tables/accounts/records", map[string]any{
		"key":   "acct-1",
		"value": map[string]any{"owner": "Duplicate"},
	}, nil); code != http.StatusConflict {
		t.Fatalf("expected 409 duplicate insert, got %d", code)
	}

	// Update acct-1 and delete acct-2.
	if code := doJSON(t, client1, http.MethodPut, baseURL+"/api/v1/databases/quickdb_app/tables/accounts/records/acct-1", map[string]any{
		"value": map[string]any{"owner": "Alice", "balance": 750},
	}, nil); code != http.StatusOK {
		t.Fatalf("expected 200 update acct-1, got %d", code)
	}
	if code := doJSON(t, client1, http.MethodDelete, baseURL+"/api/v1/databases/quickdb_app/tables/accounts/records/acct-2", nil, nil); code != http.StatusOK {
		t.Fatalf("expected 200 delete acct-2, got %d", code)
	}

	// Stop server 1 completely.
	ctx1, cancel1 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel1()
	if err := srv1.Shutdown(ctx1); err != nil {
		t.Fatalf("shutdown srv1: %v", err)
	}
	if err := eng1.Close(); err != nil {
		t.Fatalf("close eng1: %v", err)
	}
	closed1 = true

	// Phase B: Boot a brand-new server instance against the exact same DataDir.
	eng2, srv2 := openServerInstance(t, dataDir)
	t.Cleanup(func() {
		ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel2()
		_ = srv2.Shutdown(ctx2)
		_ = eng2.Close()
	})
	client2 := newHandlerClient(srv2.Handler())

	var listResp protocol.ListRecordsResponse
	if code := doJSON(t, client2, http.MethodGet, baseURL+"/api/v1/databases/quickdb_app/tables/accounts/records", nil, &listResp); code != http.StatusOK {
		t.Fatalf("expected 200 scan after restart, got %d", code)
	}
	if listResp.Count != 1 || listResp.Records[0].Key != "acct-1" {
		t.Fatalf("expected only acct-1 after restart, got %+v", listResp)
	}

	var gotAcct1 protocol.RecordResponse
	if code := doJSON(t, client2, http.MethodGet, baseURL+"/api/v1/databases/quickdb_app/tables/accounts/records/acct-1", nil, &gotAcct1); code != http.StatusOK {
		t.Fatalf("expected 200 get acct-1 after restart, got %d", code)
	}
	var payload map[string]any
	if err := json.Unmarshal(gotAcct1.Value, &payload); err != nil {
		t.Fatalf("unmarshal acct-1 value: %v", err)
	}
	if payload["balance"] != float64(750) {
		t.Fatalf("expected balance 750 after restart, got %v", payload)
	}

	// Deleted record must remain 404 after restart.
	if code := doJSON(t, client2, http.MethodGet, baseURL+"/api/v1/databases/quickdb_app/tables/accounts/records/acct-2", nil, nil); code != http.StatusNotFound {
		t.Fatalf("expected 404 for deleted acct-2 after restart, got %d", code)
	}

	// Subsequent write after restart succeeds with strictly higher LSN.
	var rec3 protocol.RecordResponse
	if code := doJSON(t, client2, http.MethodPost, baseURL+"/api/v1/databases/quickdb_app/tables/accounts/records", map[string]any{
		"key":   "acct-3",
		"value": map[string]any{"owner": "Charlie", "balance": 120},
	}, &rec3); code != http.StatusCreated {
		t.Fatalf("expected 201 insert acct-3 after restart, got %d", code)
	}
	if rec3.LSN <= gotAcct1.LSN {
		t.Fatalf("expected post-restart LSN (%d) > pre-restart LSN (%d)", rec3.LSN, gotAcct1.LSN)
	}

	// Integrity check on restarted server must pass.
	var integrity protocol.IntegrityResponse
	if code := doJSON(t, client2, http.MethodGet, baseURL+"/api/v1/admin/integrity", nil, &integrity); code != http.StatusOK {
		t.Fatalf("expected 200 integrity, got %d", code)
	}
	if !integrity.Valid || integrity.FilesChecked != 1 {
		t.Fatalf("expected valid integrity after restart, got %+v", integrity)
	}

	// Checkpoint endpoint works on restarted server.
	var cp protocol.CheckpointResponse
	if code := doJSON(t, client2, http.MethodPost, baseURL+"/api/v1/admin/checkpoint", nil, &cp); code != http.StatusOK {
		t.Fatalf("expected 200 checkpoint, got %d", code)
	}
	if cp.Status != "ok" || cp.LastLSN == 0 {
		t.Fatalf("unexpected checkpoint response: %+v", cp)
	}
}
