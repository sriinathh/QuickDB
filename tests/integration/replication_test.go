package integration_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/quickdb/quick-db/internal/engine"
	"github.com/quickdb/quick-db/internal/replication"
	"github.com/quickdb/quick-db/internal/server"
	"github.com/quickdb/quick-db/pkg/config"
	"github.com/quickdb/quick-db/pkg/protocol"
)

func TestPrimaryReplicaReplicationAndPromotion(t *testing.T) {
	primaryCfg := config.DefaultConfig()
	primaryCfg.DataDir = t.TempDir()
	primaryCfg.SyncOnWrite = false
	primaryCfg.NodeRole = replication.RolePrimary

	primaryEng, err := engine.Open(primaryCfg)
	if err != nil {
		t.Fatalf("open primary engine: %v", err)
	}
	primarySrv, err := server.New(primaryCfg, primaryEng, nil)
	if err != nil {
		_ = primaryEng.Close()
		t.Fatalf("create primary server: %v", err)
	}

	replicaCfg := config.DefaultConfig()
	replicaCfg.DataDir = t.TempDir()
	replicaCfg.SyncOnWrite = false
	replicaCfg.NodeRole = replication.RoleReplica
	replicaCfg.PrimaryURL = "http://primary.local"

	replicaEng, err := engine.Open(replicaCfg)
	if err != nil {
		_ = primarySrv.Shutdown(context.Background())
		_ = primaryEng.Close()
		t.Fatalf("open replica engine: %v", err)
	}
	replicaSrv, err := server.New(replicaCfg, replicaEng, nil)
	if err != nil {
		_ = replicaEng.Close()
		_ = primarySrv.Shutdown(context.Background())
		_ = primaryEng.Close()
		t.Fatalf("create replica server: %v", err)
	}

	t.Cleanup(func() {
		_ = replicaSrv.Shutdown(context.Background())
		_ = replicaEng.Close()
		_ = primarySrv.Shutdown(context.Background())
		_ = primaryEng.Close()
	})

	primaryClient := newHandlerClient(primarySrv.Handler())
	replicaClient := newHandlerClient(replicaSrv.Handler())
	replicaSrv.ReplicationManager().SetHTTPClient(primaryClient)

	// 1. Write schema and data to primary.
	if status := doJSON(t, primaryClient, http.MethodPost, "http://primary.local/api/v1/databases", protocol.CreateDatabaseRequest{Name: "repdb"}, nil); status != http.StatusCreated {
		t.Fatalf("primary create db status=%d", status)
	}
	if status := doJSON(t, primaryClient, http.MethodPost, "http://primary.local/api/v1/databases/repdb/query", protocol.SQLQueryRequest{
		SQL: "CREATE TABLE items (id INT PRIMARY KEY, title TEXT NOT NULL)",
	}, nil); status != http.StatusOK {
		t.Fatalf("primary create table status=%d", status)
	}

	var prepResp protocol.PrepareSQLResponse
	if status := doJSON(t, primaryClient, http.MethodPost, "http://primary.local/api/v1/prepared", protocol.PrepareSQLRequest{
		Database: "repdb",
		SQL:      "INSERT INTO items (id, title) VALUES ($1, $2)",
	}, &prepResp); status != http.StatusCreated {
		t.Fatalf("primary prepare status=%d", status)
	}
	if status := doJSON(t, primaryClient, http.MethodPost, "http://primary.local/api/v1/prepared/"+prepResp.ID+"/execute", protocol.ExecutePreparedRequest{
		Params: []any{1, "Replicated Item A"},
	}, nil); status != http.StatusOK {
		t.Fatalf("primary execute prepared 1 status=%d", status)
	}
	if status := doJSON(t, primaryClient, http.MethodPost, "http://primary.local/api/v1/prepared/"+prepResp.ID+"/execute", protocol.ExecutePreparedRequest{
		Params: []any{2, "Replicated Item B"},
	}, nil); status != http.StatusOK {
		t.Fatalf("primary execute prepared 2 status=%d", status)
	}

	// 2. Replica must reject direct write attempts with 403 READ_ONLY_REPLICA.
	var errEnv protocol.ErrorResponse
	if status := doJSON(t, replicaClient, http.MethodPost, "http://replica.local/api/v1/databases", protocol.CreateDatabaseRequest{Name: "illegal"}, &errEnv); status != http.StatusForbidden {
		t.Fatalf("expected 403 on replica create db, got %d (%+v)", status, errEnv)
	}
	if errEnv.Error.Code != "READ_ONLY_REPLICA" {
		t.Fatalf("expected READ_ONLY_REPLICA error code, got %q", errEnv.Error.Code)
	}

	// 3. Synchronize WAL from primary to replica and verify reads on replica.
	appliedCount, err := replicaSrv.ReplicationManager().SyncOnce(context.Background())
	if err != nil {
		t.Fatalf("replica sync failed: %v", err)
	}
	if appliedCount == 0 {
		t.Fatalf("expected replicated WAL entries > 0")
	}

	var selResp protocol.SQLQueryResponse
	if status := doJSON(t, replicaClient, http.MethodPost, "http://replica.local/api/v1/databases/repdb/query", protocol.SQLQueryRequest{
		SQL: "SELECT id, title FROM items ORDER BY id ASC",
	}, &selResp); status != http.StatusOK {
		t.Fatalf("replica read select status=%d", status)
	}
	if len(selResp.Rows) != 2 || selResp.Rows[1][1] != "Replicated Item B" {
		t.Fatalf("unexpected replicated rows on replica: %+v", selResp.Rows)
	}

	var repStatus protocol.ReplicationStatusResponse
	if status := doJSON(t, replicaClient, http.MethodGet, "http://replica.local/api/v1/replication/status", nil, &repStatus); status != http.StatusOK {
		t.Fatalf("replica status code=%d", status)
	}
	if repStatus.Role != replication.RoleReplica || repStatus.AppliedLSN == 0 {
		t.Fatalf("unexpected replica status: %+v", repStatus)
	}

	var primStatus protocol.ReplicationStatusResponse
	if status := doJSON(t, primaryClient, http.MethodGet, "http://primary.local/api/v1/replication/status", nil, &primStatus); status != http.StatusOK {
		t.Fatalf("primary status code=%d", status)
	}
	if len(primStatus.ReplicaHeartbeats) == 0 {
		t.Fatalf("expected primary to record replica heartbeat, got %+v", primStatus)
	}

	// 4. Promote replica to writable primary and verify writes succeed afterward.
	var promoteResp protocol.ReplicationPromoteResponse
	if status := doJSON(t, replicaClient, http.MethodPost, "http://replica.local/api/v1/replication/promote", nil, &promoteResp); status != http.StatusOK {
		t.Fatalf("promote replica status=%d", status)
	}
	if promoteResp.PreviousRole != replication.RoleReplica || promoteResp.CurrentRole != replication.RolePrimary {
		t.Fatalf("unexpected promote response: %+v", promoteResp)
	}

	if status := doJSON(t, replicaClient, http.MethodPost, "http://replica.local/api/v1/databases/repdb/query", protocol.SQLQueryRequest{
		SQL: "INSERT INTO items (id, title) VALUES (3, 'Post-Promotion Item C')",
	}, nil); status != http.StatusOK {
		t.Fatalf("expected write to succeed after promotion, got status=%d", status)
	}

	var postPromoteSel protocol.SQLQueryResponse
	if status := doJSON(t, replicaClient, http.MethodPost, "http://replica.local/api/v1/databases/repdb/query", protocol.SQLQueryRequest{
		SQL: "SELECT COUNT(*) FROM items",
	}, &postPromoteSel); status != http.StatusOK {
		t.Fatalf("post-promotion select status=%d", status)
	}
	if len(postPromoteSel.Rows) != 1 || postPromoteSel.Rows[0][0] != float64(3) {
		t.Fatalf("expected 3 items after promotion write, got %+v", postPromoteSel.Rows)
	}
}
