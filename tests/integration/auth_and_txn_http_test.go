package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quickdb/quick-db/internal/auth"
	"github.com/quickdb/quick-db/internal/engine"
	"github.com/quickdb/quick-db/internal/security"
	"github.com/quickdb/quick-db/internal/server"
	"github.com/quickdb/quick-db/pkg/config"
	"github.com/quickdb/quick-db/pkg/protocol"
)

func doAuthedJSON(t *testing.T, client *http.Client, method, url string, headers map[string]string, body any, dst any) int {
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
	req.RemoteAddr = "192.0.2.10:12345"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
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
	if dst != nil && len(respBytes) > 0 {
		if err := json.Unmarshal(respBytes, dst); err != nil {
			t.Fatalf("unmarshal %s %s (%s): %v", method, url, string(respBytes), err)
		}
	}
	return resp.StatusCode
}

func openAuthedServer(t *testing.T, dataDir string, rps float64, burst int) (*engine.Engine, *server.Server) {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.DataDir = dataDir
	cfg.AuthEnabled = true
	cfg.RateLimitRPS = rps
	cfg.RateLimitBurst = burst

	eng, err := engine.Open(cfg)
	if err != nil {
		t.Fatalf("open engine: %v", err)
	}
	srv, err := server.New(cfg, eng, nil)
	if err != nil {
		_ = eng.Close()
		t.Fatalf("new server: %v", err)
	}
	srv.AuthManager().SetArgon2idParams(security.Argon2idParams{
		MemoryKB: 8 * 1024, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 32,
	})
	return eng, srv
}

func TestServerAuthRBACTenantIsolationAuditAndTransactions(t *testing.T) {
	dataDir := t.TempDir()
	const baseURL = "http://quickdb.local"

	eng1, srv1 := openAuthedServer(t, dataDir, 0, 0)
	closed1 := false
	t.Cleanup(func() {
		if !closed1 {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = srv1.Shutdown(ctx)
			_ = eng1.Close()
		}
	})
	client1 := newHandlerClient(srv1.Handler())

	// 1. Unauthenticated requests must be rejected with 401.
	if code := doAuthedJSON(t, client1, http.MethodGet, baseURL+"/api/v1/databases", nil, nil, nil); code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without auth, got %d", code)
	}

	// 2. Bootstrap initial admin and login.
	if code := doAuthedJSON(t, client1, http.MethodPost, baseURL+"/api/v1/auth/bootstrap", nil, protocol.BootstrapAdminRequest{
		Username: "admin", Password: "AdminSecret#123",
	}, nil); code != http.StatusCreated {
		t.Fatalf("expected 201 bootstrap admin, got %d", code)
	}
	var loginResp protocol.LoginResponse
	if code := doAuthedJSON(t, client1, http.MethodPost, baseURL+"/api/v1/auth/login", nil, protocol.LoginRequest{
		Username: "admin", Password: "AdminSecret#123",
	}, &loginResp); code != http.StatusOK {
		t.Fatalf("expected 200 admin login, got %d", code)
	}
	adminHdr := map[string]string{"Authorization": "Bearer " + loginResp.Token}

	// 3. Create isolated databases db_alpha and db_beta, plus tenant-scoped users.
	for _, db := range []string{"db_alpha", "db_beta"} {
		if code := doAuthedJSON(t, client1, http.MethodPost, baseURL+"/api/v1/databases", adminHdr, protocol.CreateDatabaseRequest{Name: db}, nil); code != http.StatusCreated {
			t.Fatalf("create %s: got %d", db, code)
		}
	}
	if code := doAuthedJSON(t, client1, http.MethodPost, baseURL+"/api/v1/users", adminHdr, protocol.CreateUserRequest{
		Username: "dev_alpha", Password: "DevAlpha#123", Role: string(auth.RoleDeveloper), AllowedDatabases: []string{"db_alpha"},
	}, nil); code != http.StatusCreated {
		t.Fatalf("create dev_alpha: got %d", code)
	}
	if code := doAuthedJSON(t, client1, http.MethodPost, baseURL+"/api/v1/users", adminHdr, protocol.CreateUserRequest{
		Username: "ro_alpha", Password: "ReadAlpha#123", Role: string(auth.RoleReadOnly), AllowedDatabases: []string{"db_alpha"},
	}, nil); code != http.StatusCreated {
		t.Fatalf("create ro_alpha: got %d", code)
	}

	var devLogin, roLogin protocol.LoginResponse
	_ = doAuthedJSON(t, client1, http.MethodPost, baseURL+"/api/v1/auth/login", nil, protocol.LoginRequest{Username: "dev_alpha", Password: "DevAlpha#123"}, &devLogin)
	_ = doAuthedJSON(t, client1, http.MethodPost, baseURL+"/api/v1/auth/login", nil, protocol.LoginRequest{Username: "ro_alpha", Password: "ReadAlpha#123"}, &roLogin)
	devHdr := map[string]string{"Authorization": "Bearer " + devLogin.Token}
	roHdr := map[string]string{"Authorization": "Bearer " + roLogin.Token}

	// 4. Tenant isolation: dev_alpha only sees db_alpha and gets 403 on db_beta.
	var devDBs protocol.ListDatabasesResponse
	if code := doAuthedJSON(t, client1, http.MethodGet, baseURL+"/api/v1/databases", devHdr, nil, &devDBs); code != http.StatusOK {
		t.Fatalf("dev list dbs: got %d", code)
	}
	if len(devDBs.Databases) != 1 || devDBs.Databases[0].Name != "db_alpha" {
		t.Fatalf("expected only db_alpha visible to dev_alpha, got %+v", devDBs)
	}
	if code := doAuthedJSON(t, client1, http.MethodGet, baseURL+"/api/v1/databases/db_beta/tables", devHdr, nil, nil); code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-tenant db_beta access, got %d", code)
	}

	// 5. dev_alpha creates SQL table & API key; ro_alpha can read but not write.
	if code := doAuthedJSON(t, client1, http.MethodPost, baseURL+"/api/v1/databases/db_alpha/query", devHdr, protocol.SQLQueryRequest{
		SQL: "CREATE TABLE items (id INT PRIMARY KEY, name TEXT NOT NULL);",
	}, nil); code != http.StatusOK {
		t.Fatalf("dev create table: got %d", code)
	}
	if code := doAuthedJSON(t, client1, http.MethodPost, baseURL+"/api/v1/databases/db_alpha/query", roHdr, protocol.SQLQueryRequest{
		SQL: "INSERT INTO items (id, name) VALUES (1, 'forbidden');",
	}, nil); code != http.StatusForbidden {
		t.Fatalf("expected 403 for readonly INSERT, got %d", code)
	}

	var keyResp protocol.CreateAPIKeyResponse
	if code := doAuthedJSON(t, client1, http.MethodPost, baseURL+"/api/v1/api-keys", devHdr, protocol.CreateAPIKeyRequest{
		Name: "svc-key", Role: string(auth.RoleDeveloper), AllowedDatabases: []string{"db_alpha"},
	}, &keyResp); code != http.StatusCreated {
		t.Fatalf("create api key: got %d", code)
	}
	apiKeyHdr := map[string]string{"X-API-Key": keyResp.Key}

	// 6. HTTP Transaction workflow: rollback then commit via X-API-Key.
	var txn1 protocol.TxnResponse
	if code := doAuthedJSON(t, client1, http.MethodPost, baseURL+"/api/v1/transactions", apiKeyHdr, protocol.BeginTxnRequest{IsolationLevel: "SERIALIZABLE"}, &txn1); code != http.StatusCreated {
		t.Fatalf("begin txn1: got %d", code)
	}
	if code := doAuthedJSON(t, client1, http.MethodPost, fmt.Sprintf("%s/api/v1/transactions/%d/query", baseURL, txn1.TransactionID), apiKeyHdr, protocol.SQLQueryRequest{
		Database: "db_alpha", SQL: "INSERT INTO items (id, name) VALUES (10, 'rolled-back');",
	}, nil); code != http.StatusOK {
		t.Fatalf("txn1 insert: got %d", code)
	}
	if code := doAuthedJSON(t, client1, http.MethodPost, fmt.Sprintf("%s/api/v1/transactions/%d/rollback", baseURL, txn1.TransactionID), apiKeyHdr, nil, nil); code != http.StatusOK {
		t.Fatalf("txn1 rollback: got %d", code)
	}

	var txn2 protocol.TxnResponse
	if code := doAuthedJSON(t, client1, http.MethodPost, baseURL+"/api/v1/transactions", apiKeyHdr, protocol.BeginTxnRequest{}, &txn2); code != http.StatusCreated {
		t.Fatalf("begin txn2: got %d", code)
	}
	if code := doAuthedJSON(t, client1, http.MethodPost, fmt.Sprintf("%s/api/v1/transactions/%d/query", baseURL, txn2.TransactionID), apiKeyHdr, protocol.SQLQueryRequest{
		Database: "db_alpha", SQL: "INSERT INTO items (id, name) VALUES (20, 'durable-item');",
	}, nil); code != http.StatusOK {
		t.Fatalf("txn2 insert: got %d", code)
	}
	if code := doAuthedJSON(t, client1, http.MethodPost, fmt.Sprintf("%s/api/v1/transactions/%d/commit", baseURL, txn2.TransactionID), apiKeyHdr, nil, nil); code != http.StatusOK {
		t.Fatalf("txn2 commit: got %d", code)
	}

	// Shutdown server 1 and verify audit log never leaks secrets.
	ctx1, cancel1 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel1()
	_ = srv1.Shutdown(ctx1)
	_ = eng1.Close()
	closed1 = true

	auditRaw, err := os.ReadFile(filepath.Join(dataDir, "logs", "audit.log"))
	if err != nil || len(auditRaw) == 0 {
		t.Fatalf("expected non-empty audit.log, err=%v", err)
	}
	auditText := string(auditRaw)
	if strings.Contains(auditText, "AdminSecret#123") || strings.Contains(auditText, keyResp.Key) {
		t.Fatalf("audit log leaked raw credentials!")
	}

	// 7. Restart server with rate limiting enabled and verify committed txn data + rate limit!
	eng2, srv2 := openAuthedServer(t, dataDir, 1, 3)
	t.Cleanup(func() {
		ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel2()
		_ = srv2.Shutdown(ctx2)
		_ = eng2.Close()
	})
	client2 := newHandlerClient(srv2.Handler())

	var selResp protocol.SQLQueryResponse
	if code := doAuthedJSON(t, client2, http.MethodPost, baseURL+"/api/v1/databases/db_alpha/query", roHdr, protocol.SQLQueryRequest{
		SQL: "SELECT id, name FROM items ORDER BY id ASC;",
	}, &selResp); code != http.StatusOK {
		t.Fatalf("ro_alpha select after restart: got %d", code)
	}
	if len(selResp.Rows) != 1 || selResp.Rows[0][0] != float64(20) || selResp.Rows[0][1] != "durable-item" {
		t.Fatalf("unexpected rows after restart: %+v", selResp.Rows)
	}

	// Exhaust burst (2 more requests allowed, 4th returns 429).
	_ = doAuthedJSON(t, client2, http.MethodGet, baseURL+"/healthz", nil, nil, nil)
	_ = doAuthedJSON(t, client2, http.MethodGet, baseURL+"/healthz", nil, nil, nil)
	if code := doAuthedJSON(t, client2, http.MethodGet, baseURL+"/healthz", nil, nil, nil); code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 Too Many Requests when rate limit exceeded, got %d", code)
	}
}
