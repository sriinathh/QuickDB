package integration_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/quickdb/quick-db/pkg/protocol"
)

func TestServerBackupRestoreStorageMonitoringAndQueryHistory(t *testing.T) {
	dataDir := t.TempDir()
	const baseURL = "http://quickdb.local"

	eng, srv := openServerInstance(t, dataDir)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		_ = eng.Close()
	})
	client := newHandlerClient(srv.Handler())

	// Seed SQL database, table, and records
	if code := doJSON(t, client, http.MethodPost, baseURL+"/api/v1/query", protocol.SQLQueryRequest{
		SQL: "CREATE DATABASE prod;",
	}, nil); code != http.StatusOK {
		t.Fatalf("create db: got %d", code)
	}
	if code := doJSON(t, client, http.MethodPost, baseURL+"/api/v1/databases/prod/query", protocol.SQLQueryRequest{
		SQL: "CREATE TABLE items (id INT PRIMARY KEY, title TEXT NOT NULL);",
	}, nil); code != http.StatusOK {
		t.Fatalf("create table: got %d", code)
	}
	if code := doJSON(t, client, http.MethodPost, baseURL+"/api/v1/databases/prod/query", protocol.SQLQueryRequest{
		SQL: "INSERT INTO items (id, title) VALUES (1, 'Snapshot Item');",
	}, nil); code != http.StatusOK {
		t.Fatalf("insert item: got %d", code)
	}

	// Create backup
	var backup protocol.BackupDTO
	if code := doJSON(t, client, http.MethodPost, baseURL+"/api/v1/admin/backups", protocol.CreateBackupRequest{
		Label: "pre_delete",
	}, &backup); code != http.StatusCreated {
		t.Fatalf("create backup: got %d", code)
	}
	if backup.ID == "" || backup.SizeBytes == 0 {
		t.Fatalf("invalid backup metadata: %+v", backup)
	}

	// Mutate live state (delete row) after backup
	if code := doJSON(t, client, http.MethodPost, baseURL+"/api/v1/databases/prod/query", protocol.SQLQueryRequest{
		SQL: "DELETE FROM items WHERE id = 1;",
	}, nil); code != http.StatusOK {
		t.Fatalf("delete item: got %d", code)
	}

	// Restore backup and verify deleted row is back!
	if code := doJSON(t, client, http.MethodPost, baseURL+"/api/v1/admin/backups/"+backup.ID+"/restore", nil, nil); code != http.StatusOK {
		t.Fatalf("restore backup: got %d", code)
	}
	var sel protocol.SQLQueryResponse
	if code := doJSON(t, client, http.MethodPost, baseURL+"/api/v1/databases/prod/query", protocol.SQLQueryRequest{
		SQL: "SELECT id, title FROM items WHERE id = 1;",
	}, &sel); code != http.StatusOK {
		t.Fatalf("select after restore: got %d", code)
	}
	if len(sel.Rows) != 1 || sel.Rows[0][1] != "Snapshot Item" {
		t.Fatalf("expected Snapshot Item restored, got %+v", sel.Rows)
	}

	// Query history reflects executed SQL statements
	var histResp struct {
		History []protocol.QueryHistoryEntry `json:"history"`
	}
	if code := doJSON(t, client, http.MethodGet, baseURL+"/api/v1/query/history", nil, &histResp); code != http.StatusOK {
		t.Fatalf("query history: got %d", code)
	}
	if len(histResp.History) < 4 {
		t.Fatalf("expected >= 4 query history entries, got %d", len(histResp.History))
	}

	// Storage usage returns real byte counts
	var storageResp protocol.StorageUsageResponse
	if code := doJSON(t, client, http.MethodGet, baseURL+"/api/v1/admin/storage", nil, &storageResp); code != http.StatusOK {
		t.Fatalf("storage usage: got %d", code)
	}
	if storageResp.TotalBytes == 0 || len(storageResp.Databases) != 1 {
		t.Fatalf("unexpected storage usage response: %+v", storageResp)
	}

	// Monitoring returns current stats + time-series sample
	var mon protocol.MonitoringResponse
	if code := doJSON(t, client, http.MethodGet, baseURL+"/api/v1/admin/monitoring", nil, &mon); code != http.StatusOK {
		t.Fatalf("monitoring: got %d", code)
	}
	if len(mon.Samples) == 0 || mon.Current.TotalRecords != 1 {
		t.Fatalf("unexpected monitoring response: %+v", mon)
	}

	// Server config returns sanitized configuration
	var cfgResp protocol.ServerConfigResponse
	if code := doJSON(t, client, http.MethodGet, baseURL+"/api/v1/admin/config", nil, &cfgResp); code != http.StatusOK {
		t.Fatalf("server config: got %d", code)
	}
	if cfgResp.Version == "" {
		t.Fatalf("expected non-empty version in server config")
	}
}
