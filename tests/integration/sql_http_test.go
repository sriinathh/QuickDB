package integration_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/quickdb/quick-db/pkg/protocol"
)

func TestServerSQLQueryAndIndexRestartPersistence(t *testing.T) {
	dataDir := t.TempDir()
	const baseURL = "http://quickdb.local"

	eng1, srv1 := openServerInstance(t, dataDir)
	closed1 := false
	t.Cleanup(func() {
		if !closed1 {
			_ = eng1.Close()
		}
	})
	client1 := newHandlerClient(srv1.Handler())

	// Create DB and SQL table via /api/v1/query
	var qResp protocol.SQLQueryResponse
	if code := doJSON(t, client1, http.MethodPost, baseURL+"/api/v1/query", protocol.SQLQueryRequest{
		SQL: "CREATE DATABASE crm;",
	}, &qResp); code != http.StatusOK {
		t.Fatalf("expected 200 create db via sql, got %d", code)
	}

	if code := doJSON(t, client1, http.MethodPost, baseURL+"/api/v1/databases/crm/query", protocol.SQLQueryRequest{
		SQL: "CREATE TABLE contacts (id INT PRIMARY KEY, company TEXT NOT NULL, score INT);",
	}, &qResp); code != http.StatusOK {
		t.Fatalf("expected 200 create table via sql, got %d", code)
	}

	// Verify schema endpoint
	var schemaResp protocol.TableSchemaResponse
	if code := doJSON(t, client1, http.MethodGet, baseURL+"/api/v1/databases/crm/tables/contacts/schema", nil, &schemaResp); code != http.StatusOK {
		t.Fatalf("expected 200 get schema, got %d", code)
	}
	if schemaResp.PrimaryKey != "id" || len(schemaResp.Columns) != 3 {
		t.Fatalf("unexpected table schema response: %+v", schemaResp)
	}

	// Create secondary index via REST endpoint
	var idxResp protocol.IndexResponse
	if code := doJSON(t, client1, http.MethodPost, baseURL+"/api/v1/databases/crm/tables/contacts/indexes", protocol.CreateIndexRequest{
		Name:   "idx_contacts_company",
		Column: "company",
	}, &idxResp); code != http.StatusCreated {
		t.Fatalf("expected 201 create index, got %d", code)
	}

	if code := doJSON(t, client1, http.MethodPost, baseURL+"/api/v1/databases/crm/query", protocol.SQLQueryRequest{
		SQL: "INSERT INTO contacts (id, company, score) VALUES (1, 'Acme', 90), (2, 'Globex', 75), (3, 'Acme', 95);",
	}, &qResp); code != http.StatusOK || qResp.RowsAffected != 3 {
		t.Fatalf("expected 200 insert 3 rows, got code=%d resp=%+v", code, qResp)
	}

	// Restart server cleanly
	ctx1, cancel1 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel1()
	_ = srv1.Shutdown(ctx1)
	_ = eng1.Close()
	closed1 = true

	eng2, srv2 := openServerInstance(t, dataDir)
	t.Cleanup(func() {
		ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel2()
		_ = srv2.Shutdown(ctx2)
		_ = eng2.Close()
	})
	client2 := newHandlerClient(srv2.Handler())

	// Query via secondary B+ Tree index after restart
	var selResp protocol.SQLQueryResponse
	if code := doJSON(t, client2, http.MethodPost, baseURL+"/api/v1/databases/crm/query", protocol.SQLQueryRequest{
		SQL: "SELECT id, score FROM contacts WHERE company = 'Acme' ORDER BY score DESC;",
	}, &selResp); code != http.StatusOK {
		t.Fatalf("expected 200 select after restart, got %d", code)
	}
	if !strings.HasPrefix(selResp.Plan, "IndexLookup(idx_contacts_company") {
		t.Fatalf("expected IndexLookup(idx_contacts_company) after restart, got %q", selResp.Plan)
	}
	if len(selResp.Rows) != 2 || selResp.Rows[0][0] != float64(3) || selResp.Rows[1][0] != float64(1) {
		t.Fatalf("unexpected rows after restart: %+v", selResp.Rows)
	}

	// List indexes endpoint
	var listIdx protocol.ListIndexesResponse
	if code := doJSON(t, client2, http.MethodGet, baseURL+"/api/v1/databases/crm/tables/contacts/indexes", nil, &listIdx); code != http.StatusOK {
		t.Fatalf("expected 200 list indexes, got %d", code)
	}
	if len(listIdx.Indexes) != 2 {
		t.Fatalf("expected 2 indexes (pk + secondary), got %+v", listIdx.Indexes)
	}
}
