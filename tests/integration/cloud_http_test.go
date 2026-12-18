package integration_test

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestCloudSelfServiceRegistrationTenantsQuotasAndBilling(t *testing.T) {
	dataDir := t.TempDir()
	const baseURL = "http://quickdb.local"

	eng, srv := openAuthedServer(t, dataDir, 0, 0)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		_ = eng.Close()
	})
	client := newHandlerClient(srv.Handler())

	// 1. Public catalog plans
	var plansResp struct {
		Plans []map[string]any `json:"plans"`
	}
	if code := doAuthedJSON(t, client, http.MethodGet, baseURL+"/api/v1/cloud/plans", nil, nil, &plansResp); code != http.StatusOK {
		t.Fatalf("expected 200 cloud plans, got %d", code)
	}
	if len(plansResp.Plans) != 3 {
		t.Fatalf("expected 3 plans, got %+v", plansResp.Plans)
	}

	// 2. Developer A and Developer B self-register via /api/v1/cloud/register
	var regA, regB struct {
		Token string `json:"token"`
	}
	if code := doAuthedJSON(t, client, http.MethodPost, baseURL+"/api/v1/cloud/register", nil, map[string]string{
		"username": "alice",
		"password": "AliceCloud#123",
		"org_slug": "org-a",
		"org_name": "Org A",
	}, &regA); code != http.StatusCreated {
		t.Fatalf("register A: got %d", code)
	}
	if code := doAuthedJSON(t, client, http.MethodPost, baseURL+"/api/v1/cloud/register", nil, map[string]string{
		"username": "bob",
		"password": "BobCloud#1234",
		"org_slug": "org-b",
		"org_name": "Org B",
	}, &regB); code != http.StatusCreated {
		t.Fatalf("register B: got %d", code)
	}
	hdrA := map[string]string{"Authorization": "Bearer " + regA.Token}
	hdrB := map[string]string{"Authorization": "Bearer " + regB.Token}

	// 3. Org A provisions 2 databases (free limit), 3rd blocked with 403 QUOTA_EXCEEDED
	var db1 struct {
		Database string `json:"database"`
	}
	if code := doAuthedJSON(t, client, http.MethodPost, baseURL+"/api/v1/cloud/orgs/org-a/databases", hdrA, map[string]string{"name": "app1"}, &db1); code != http.StatusCreated {
		t.Fatalf("create org-a db1: got %d", code)
	}
	if code := doAuthedJSON(t, client, http.MethodPost, baseURL+"/api/v1/cloud/orgs/org-a/databases", hdrA, map[string]string{"name": "app2"}, nil); code != http.StatusCreated {
		t.Fatalf("create org-a db2: got %d", code)
	}
	if code := doAuthedJSON(t, client, http.MethodPost, baseURL+"/api/v1/cloud/orgs/org-a/databases", hdrA, map[string]string{"name": "app3"}, nil); code != http.StatusForbidden {
		t.Fatalf("expected 403 quota exceeded on 3rd free db, got %d", code)
	}

	// 4. Tenant isolation: Org B cannot access Org A's org or database!
	if code := doAuthedJSON(t, client, http.MethodGet, baseURL+"/api/v1/cloud/orgs/org-a", hdrB, nil, nil); code != http.StatusForbidden {
		t.Fatalf("expected 403 when Org B reads Org A, got %d", code)
	}
	if code := doAuthedJSON(t, client, http.MethodPost, baseURL+"/api/v1/databases/"+db1.Database+"/query", hdrB, map[string]string{
		"sql": "SHOW TABLES;",
	}, nil); code != http.StatusForbidden {
		t.Fatalf("expected 403 when Org B queries Org A database, got %d", code)
	}

	// 5. Org A runs SQL on its database, upgrades to pro, creates 3rd DB, and generates an invoice
	if code := doAuthedJSON(t, client, http.MethodPost, baseURL+"/api/v1/databases/"+db1.Database+"/query", hdrA, map[string]string{
		"sql": "CREATE TABLE events (id INT PRIMARY KEY, kind TEXT NOT NULL);",
	}, nil); code != http.StatusOK {
		t.Fatalf("org-a sql create table: got %d", code)
	}
	if code := doAuthedJSON(t, client, http.MethodPost, baseURL+"/api/v1/cloud/orgs/org-a/subscription", hdrA, map[string]string{"plan_id": "pro"}, nil); code != http.StatusOK {
		t.Fatalf("org-a upgrade to pro: got %d", code)
	}
	if code := doAuthedJSON(t, client, http.MethodPost, baseURL+"/api/v1/cloud/orgs/org-a/databases", hdrA, map[string]string{"name": "app3"}, nil); code != http.StatusCreated {
		t.Fatalf("expected 201 for 3rd db after pro upgrade, got %d", code)
	}

	var inv struct {
		ID         string `json:"id"`
		TotalCents int64  `json:"total_cents"`
		QueryCount uint64 `json:"query_count"`
	}
	if code := doAuthedJSON(t, client, http.MethodPost, baseURL+"/api/v1/cloud/orgs/org-a/invoices/generate", hdrA, nil, &inv); code != http.StatusCreated {
		t.Fatalf("generate org-a invoice: got %d", code)
	}
	if inv.TotalCents < 2900 || inv.QueryCount < 1 {
		t.Fatalf("unexpected org-a invoice: %+v", inv)
	}
}
