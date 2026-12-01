package unit_test

import (
	"testing"

	"github.com/sonadb/sona-db/internal/cloud"
	sonaerr "github.com/sonadb/sona-db/pkg/errors"
)

func TestCloudOrganizationsQuotasBillingAndPersistence(t *testing.T) {
	dir := t.TempDir()
	mgr, err := cloud.Open(dir)
	if err != nil {
		t.Fatalf("open cloud mgr: %v", err)
	}

	orgA, err := mgr.CreateOrganization("acme", "Acme Corp", "alice", "free")
	if err != nil {
		t.Fatalf("create org acme: %v", err)
	}
	if orgA.MaxDatabases != 2 {
		t.Fatalf("expected free max_databases=2, got %d", orgA.MaxDatabases)
	}

	// Cross-tenant access must be denied.
	if _, err := mgr.GetOrganization("acme", "bob", false); !sonaerr.Is(err, sonaerr.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for non-member bob, got %v", err)
	}

	// Provision 2 databases (free limit), then 3rd must fail with ErrQuotaExceeded.
	for _, logical := range []string{"db1", "db2"} {
		if err := mgr.CanCreateDatabase("acme", "alice", false); err != nil {
			t.Fatalf("can create %s: %v", logical, err)
		}
		phys, err := cloud.PhysicalDBName("acme", logical)
		if err != nil {
			t.Fatalf("physical name: %v", err)
		}
		if err := mgr.RegisterDatabase("acme", phys); err != nil {
			t.Fatalf("register %s: %v", phys, err)
		}
	}
	if err := mgr.CanCreateDatabase("acme", "alice", false); !sonaerr.Is(err, sonaerr.ErrQuotaExceeded) {
		t.Fatalf("expected ErrQuotaExceeded on 3rd free database, got %v", err)
	}

	// Storage quota enforcement check.
	if err := mgr.CheckStorageQuota("org_acme_db1", 60*1024*1024); !sonaerr.Is(err, sonaerr.ErrQuotaExceeded) {
		t.Fatalf("expected ErrQuotaExceeded when storage exceeds 50MiB, got %v", err)
	}

	// Upgrade to pro plan and verify higher quota + usage invoice generation.
	upgraded, err := mgr.UpdateSubscription("acme", "pro", "alice", false)
	if err != nil {
		t.Fatalf("upgrade subscription: %v", err)
	}
	if upgraded.MaxDatabases != 10 {
		t.Fatalf("expected pro max_databases=10, got %d", upgraded.MaxDatabases)
	}
	if err := mgr.CanCreateDatabase("acme", "alice", false); err != nil {
		t.Fatalf("expected 3rd database allowed after pro upgrade, got %v", err)
	}

	mgr.RecordQuery("org_acme_db1")
	inv, err := mgr.GenerateInvoice("acme", 1024*1024, "alice", false)
	if err != nil {
		t.Fatalf("generate invoice: %v", err)
	}
	if inv.TotalCents < 2900 || inv.QueryCount != 1 {
		t.Fatalf("unexpected invoice totals: %+v", inv)
	}

	// Reopen cloud manager from disk and verify orgs & invoices persist.
	mgr2, err := cloud.Open(dir)
	if err != nil {
		t.Fatalf("reopen cloud mgr: %v", err)
	}
	reloaded, err := mgr2.GetOrganization("acme", "alice", false)
	if err != nil || reloaded.PlanID != "pro" || len(reloaded.Databases) != 2 {
		t.Fatalf("unexpected reloaded org: %+v (err=%v)", reloaded, err)
	}
	invoices, err := mgr2.ListInvoices("acme", "alice", false)
	if err != nil || len(invoices) != 1 || invoices[0].ID != inv.ID {
		t.Fatalf("unexpected reloaded invoices: %+v (err=%v)", invoices, err)
	}
}
