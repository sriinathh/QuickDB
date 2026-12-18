package integration_test

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/quickdb/quick-db/internal/engine"
	"github.com/quickdb/quick-db/internal/server"
	"github.com/quickdb/quick-db/pkg/config"
	"github.com/quickdb/quick-db/pkg/protocol"
)

func TestDynamicStreamPreparedTxnsAuditAndFiltering(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.DataDir = t.TempDir()
	cfg.SyncOnWrite = false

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

	client := newHandlerClient(srv.Handler())

	// Create DB + table + insert records to test filtering and pagination.
	if status := doJSON(t, client, http.MethodPost, "http://quickdb.local/api/v1/databases", protocol.CreateDatabaseRequest{Name: "dyn"}, nil); status != http.StatusCreated {
		t.Fatalf("create db status=%d", status)
	}
	if status := doJSON(t, client, http.MethodPost, "http://quickdb.local/api/v1/databases/dyn/tables", protocol.CreateTableRequest{Name: "events"}, nil); status != http.StatusCreated {
		t.Fatalf("create table status=%d", status)
	}
	_ = doJSON(t, client, http.MethodPost, "http://quickdb.local/api/v1/databases/dyn/tables/events/records", protocol.InsertRecordRequest{Key: "e1", Value: []byte(`{"msg":"alpha"}`)}, nil)
	_ = doJSON(t, client, http.MethodPost, "http://quickdb.local/api/v1/databases/dyn/tables/events/records", protocol.InsertRecordRequest{Key: "e2", Value: []byte(`{"msg":"beta"}`)}, nil)
	_ = doJSON(t, client, http.MethodPost, "http://quickdb.local/api/v1/databases/dyn/tables/events/records", protocol.InsertRecordRequest{Key: "e3", Value: []byte(`{"msg":"alpha_two"}`)}, nil)

	var scanResp protocol.ListRecordsResponse
	if status := doJSON(t, client, http.MethodGet, "http://quickdb.local/api/v1/databases/dyn/tables/events/records?q=alpha&limit=1&offset=1", nil, &scanResp); status != http.StatusOK {
		t.Fatalf("scan filter status=%d", status)
	}
	if scanResp.TotalCount != 2 || scanResp.Count != 1 || scanResp.Records[0].Key != "e3" {
		t.Fatalf("unexpected filtered scan response: %+v", scanResp)
	}

	// KV table schema returns 200 OK with kind="kv" (no 404 spam).
	var kvSchema protocol.TableSchemaResponse
	if status := doJSON(t, client, http.MethodGet, "http://quickdb.local/api/v1/databases/dyn/tables/events/schema", nil, &kvSchema); status != http.StatusOK || kvSchema.Kind != "kv" {
		t.Fatalf("expected 200 kind=kv schema, got status=%d schema=%+v", status, kvSchema)
	}

	// SQL table creation, decoded row scan, database overview & export.
	if status := doJSON(t, client, http.MethodPost, "http://quickdb.local/api/v1/databases/dyn/query", protocol.SQLQueryRequest{
		SQL: "CREATE TABLE students (id INT PRIMARY KEY, name TEXT NOT NULL);",
	}, nil); status != http.StatusOK {
		t.Fatalf("create sql table status=%d", status)
	}
	if status := doJSON(t, client, http.MethodPost, "http://quickdb.local/api/v1/databases/dyn/query", protocol.SQLQueryRequest{
		SQL: "INSERT INTO students (id, name) VALUES (1, 'Alice');",
	}, nil); status != http.StatusOK {
		t.Fatalf("insert sql row status=%d", status)
	}
	var ovResp struct {
		Database string           `json:"database"`
		Tables   []map[string]any `json:"tables"`
	}
	if status := doJSON(t, client, http.MethodGet, "http://quickdb.local/api/v1/databases/dyn/overview", nil, &ovResp); status != http.StatusOK || len(ovResp.Tables) != 2 {
		t.Fatalf("overview status=%d resp=%+v", status, ovResp)
	}
	var expResp struct {
		Database string         `json:"database"`
		Tables   map[string]any `json:"tables"`
	}
	if status := doJSON(t, client, http.MethodGet, "http://quickdb.local/api/v1/databases/dyn/export", nil, &expResp); status != http.StatusOK || len(expResp.Tables) != 2 {
		t.Fatalf("export status=%d resp=%+v", status, expResp)
	}

	// Dev-mode API key creation, listing, and revocation succeed without 401 when AuthEnabled=false.
	var keyResp protocol.CreateAPIKeyResponse
	if status := doJSON(t, client, http.MethodPost, "http://quickdb.local/api/v1/api-keys", protocol.CreateAPIKeyRequest{
		Name: "dev-key", Role: "developer", AllowedDatabases: []string{"*"},
	}, &keyResp); status != http.StatusCreated || keyResp.Key == "" {
		t.Fatalf("dev-mode create api key status=%d resp=%+v", status, keyResp)
	}
	if status := doJSON(t, client, http.MethodDelete, "http://quickdb.local/api/v1/api-keys/"+keyResp.ID, nil, nil); status != http.StatusOK {
		t.Fatalf("dev-mode revoke api key status=%d", status)
	}

	// Prepared statement listing.
	var prepResp protocol.PrepareSQLResponse
	if status := doJSON(t, client, http.MethodPost, "http://quickdb.local/api/v1/prepared", protocol.PrepareSQLRequest{Database: "dyn", SQL: "SHOW TABLES;"}, &prepResp); status != http.StatusCreated {
		t.Fatalf("prepare status=%d", status)
	}
	var prepList struct {
		Prepared []protocol.PrepareSQLResponse `json:"prepared"`
	}
	if status := doJSON(t, client, http.MethodGet, "http://quickdb.local/api/v1/prepared", nil, &prepList); status != http.StatusOK || len(prepList.Prepared) != 1 {
		t.Fatalf("expected 1 prepared statement, status=%d list=%+v", status, prepList)
	}

	// Active transactions listing.
	var txnResp protocol.TxnResponse
	if status := doJSON(t, client, http.MethodPost, "http://quickdb.local/api/v1/transactions", protocol.BeginTxnRequest{IsolationLevel: "SERIALIZABLE"}, &txnResp); status != http.StatusCreated {
		t.Fatalf("begin txn status=%d", status)
	}
	var txnList struct {
		Transactions []protocol.TxnResponse `json:"transactions"`
	}
	if status := doJSON(t, client, http.MethodGet, "http://quickdb.local/api/v1/transactions", nil, &txnList); status != http.StatusOK || len(txnList.Transactions) != 1 {
		t.Fatalf("expected 1 active txn, status=%d list=%+v", status, txnList)
	}
	_ = doJSON(t, client, http.MethodPost, "http://quickdb.local/api/v1/transactions/1/rollback", nil, nil)

	// Audit log endpoint should contain db.create event.
	var auditResp struct {
		Events []map[string]any `json:"events"`
	}
	if status := doJSON(t, client, http.MethodGet, "http://quickdb.local/api/v1/admin/audit?limit=20", nil, &auditResp); status != http.StatusOK || len(auditResp.Events) == 0 {
		t.Fatalf("expected non-empty audit events, status=%d resp=%+v", status, auditResp)
	}

	// SSE stream emits initial telemetry frame cleanly when context cancels.
	sseCtx, cancel := context.WithCancel(context.Background())
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, "/api/v1/stream", nil)
	rec := httptest.NewRecorder()
	cancel()
	srv.Handler().ServeHTTP(rec, sseReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("unexpected SSE status=%d contentType=%q", rec.Code, rec.Header().Get("Content-Type"))
	}
	scanner := bufio.NewScanner(strings.NewReader(rec.Body.String()))
	foundData := false
	for scanner.Scan() {
		if strings.HasPrefix(scanner.Text(), "data: ") {
			foundData = true
			break
		}
	}
	if !foundData {
		t.Fatalf("expected SSE telemetry data frame, got %q", rec.Body.String())
	}
}

func TestStudioUIServingAndSPAFallback(t *testing.T) {
	studioDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(studioDir, "index.html"), []byte("<!doctype html><html><body>QuickDB Studio</body></html>"), 0o644); err != nil {
		t.Fatalf("write index.html: %v", err)
	}

	cfg := config.DefaultConfig()
	cfg.DataDir = t.TempDir()
	cfg.StudioDir = studioDir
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

	client := newHandlerClient(srv.Handler())
	resp, err := client.Get("http://quickdb.local/")
	if err != nil {
		t.Fatalf("get /: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /, got %d", resp.StatusCode)
	}

	// Unknown API route still returns 401/404 JSON rather than index.html.
	apiResp, err := client.Get("http://quickdb.local/api/v1/does-not-exist")
	if err != nil {
		t.Fatalf("get /api/v1/does-not-exist: %v", err)
	}
	_ = apiResp.Body.Close()
	if apiResp.StatusCode == http.StatusOK {
		t.Fatalf("expected error status on unknown API path, got 200")
	}
}
