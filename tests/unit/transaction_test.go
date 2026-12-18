package unit_test

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/quickdb/quick-db/internal/engine"
	"github.com/quickdb/quick-db/internal/transaction"
	"github.com/quickdb/quick-db/pkg/config"
	qdberr "github.com/quickdb/quick-db/pkg/errors"
)

func TestTransactionCommitRollbackIsolationAndReadYourOwnWrites(t *testing.T) {
	eng, _ := openTestEngine(t)
	defer eng.Close()

	if _, err := eng.ExecuteSQL("", "CREATE DATABASE bank;"); err != nil {
		t.Fatalf("create db: %v", err)
	}
	if _, err := eng.ExecuteSQL("bank", "CREATE TABLE accounts (id INT PRIMARY KEY, balance INT NOT NULL);"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := eng.ExecuteSQL("bank", "INSERT INTO accounts (id, balance) VALUES (1, 1000), (2, 500);"); err != nil {
		t.Fatalf("seed accounts: %v", err)
	}

	// Start Txn 1, transfer 200 from 1 -> 2, verify read-your-own-writes inside Txn 1,
	// verify uncommitted change is invisible outside Txn 1, then Rollback!
	txn1, err := eng.BeginTxn(transaction.IsolationSerializable)
	if err != nil {
		t.Fatalf("begin txn1: %v", err)
	}
	if _, err := eng.ExecuteSQLInTxn(txn1, "bank", "UPDATE accounts SET balance = 800 WHERE id = 1;"); err != nil {
		t.Fatalf("txn1 debit: %v", err)
	}
	if _, err := eng.ExecuteSQLInTxn(txn1, "bank", "UPDATE accounts SET balance = 700 WHERE id = 2;"); err != nil {
		t.Fatalf("txn1 credit: %v", err)
	}

	inside, err := eng.ExecuteSQLInTxn(txn1, "bank", "SELECT balance FROM accounts WHERE id = 1;")
	if err != nil || len(inside.Rows) != 1 || inside.Rows[0][0] != int64(800) {
		t.Fatalf("expected 800 inside txn1, got %+v (err=%v)", inside, err)
	}

	// Non-transactional read must still see committed 1000.
	outside, err := eng.ExecuteSQL("bank", "SELECT balance FROM accounts WHERE id = 1;")
	if err != nil || len(outside.Rows) != 1 || outside.Rows[0][0] != int64(1000) {
		t.Fatalf("expected committed 1000 outside txn1, got %+v (err=%v)", outside, err)
	}

	if err := eng.RollbackTxn(txn1); err != nil {
		t.Fatalf("rollback txn1: %v", err)
	}

	// After rollback, values remain unchanged.
	afterRB, err := eng.ExecuteSQL("bank", "SELECT balance FROM accounts ORDER BY id ASC;")
	if err != nil || afterRB.Rows[0][0] != int64(1000) || afterRB.Rows[1][0] != int64(500) {
		t.Fatalf("unexpected balances after rollback: %+v (err=%v)", afterRB, err)
	}

	// Txn 2 performs transfer and COMMITs.
	txn2, err := eng.BeginTxn(transaction.IsolationSerializable)
	if err != nil {
		t.Fatalf("begin txn2: %v", err)
	}
	if _, err := eng.ExecuteSQLInTxn(txn2, "bank", "UPDATE accounts SET balance = 800 WHERE id = 1;"); err != nil {
		t.Fatalf("txn2 debit: %v", err)
	}
	if _, err := eng.ExecuteSQLInTxn(txn2, "bank", "UPDATE accounts SET balance = 700 WHERE id = 2;"); err != nil {
		t.Fatalf("txn2 credit: %v", err)
	}
	if err := eng.CommitTxn(txn2); err != nil {
		t.Fatalf("commit txn2: %v", err)
	}

	afterCommit, err := eng.ExecuteSQL("bank", "SELECT balance FROM accounts ORDER BY id ASC;")
	if err != nil || afterCommit.Rows[0][0] != int64(800) || afterCommit.Rows[1][0] != int64(700) {
		t.Fatalf("unexpected balances after commit: %+v (err=%v)", afterCommit, err)
	}
}

func TestTransactionDeadlockDetection(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.DataDir = t.TempDir()
	cfg.LockTimeout = 2 * time.Second
	eng, err := engine.Open(cfg)
	if err != nil {
		t.Fatalf("open engine: %v", err)
	}
	defer eng.Close()

	if err := eng.CreateDatabase("dl"); err != nil {
		t.Fatalf("create db: %v", err)
	}
	if err := eng.CreateTable("dl", "kv"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := eng.Insert("dl", "kv", "k1", []byte(`"v1"`)); err != nil {
		t.Fatalf("insert k1: %v", err)
	}
	if _, err := eng.Insert("dl", "kv", "k2", []byte(`"v2"`)); err != nil {
		t.Fatalf("insert k2: %v", err)
	}

	t1, _ := eng.BeginTxn(transaction.IsolationSerializable)
	t2, _ := eng.BeginTxn(transaction.IsolationSerializable)

	// t1 locks k1, t2 locks k2.
	if err := eng.TxnPut(t1, "dl", "kv", "k1", []byte(`"t1"`)); err != nil {
		t.Fatalf("t1 lock k1: %v", err)
	}
	if err := eng.TxnPut(t2, "dl", "kv", "k2", []byte(`"t2"`)); err != nil {
		t.Fatalf("t2 lock k2: %v", err)
	}

	errCh := make(chan error, 2)
	ready := make(chan struct{})
	go func() {
		close(ready)
		errCh <- eng.TxnPut(t1, "dl", "kv", "k2", []byte(`"t1-wait"`))
	}()
	<-ready
	time.Sleep(30 * time.Millisecond)

	// t2 requesting k1 creates cycle t1 -> t2 -> t1; wait-for graph must detect immediately!
	err2 := eng.TxnPut(t2, "dl", "kv", "k1", []byte(`"t2-wait"`))
	if !qdberr.Is(err2, qdberr.ErrDeadlock) {
		t.Fatalf("expected ErrDeadlock on cycle, got %v", err2)
	}
	_ = eng.RollbackTxn(t2)

	// Now t1's blocked lock on k2 should succeed!
	if err1 := <-errCh; err1 != nil {
		t.Fatalf("expected t1 to acquire k2 after t2 rolled back, got %v", err1)
	}
	if err := eng.CommitTxn(t1); err != nil {
		t.Fatalf("commit t1: %v", err)
	}
}

func TestConcurrentTransactionsPreserveSumInvariant(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.DataDir = t.TempDir()
	cfg.SyncOnWrite = false
	cfg.LockTimeout = 3 * time.Second

	eng, err := engine.Open(cfg)
	if err != nil {
		t.Fatalf("open engine: %v", err)
	}
	defer eng.Close()

	if _, err := eng.ExecuteSQL("", "CREATE DATABASE ledger;"); err != nil {
		t.Fatalf("create db: %v", err)
	}
	if _, err := eng.ExecuteSQL("ledger", "CREATE TABLE accts (id INT PRIMARY KEY, bal INT NOT NULL);"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := eng.ExecuteSQL("ledger", "INSERT INTO accts (id, bal) VALUES (1, 1000), (2, 1000);"); err != nil {
		t.Fatalf("seed: %v", err)
	}

	const workers = 6
	const opsPerWorker = 10
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < opsPerWorker; i++ {
				txn, err := eng.BeginTxn(transaction.IsolationSerializable)
				if err != nil {
					t.Errorf("begin: %v", err)
					return
				}
				fromID, toID := 1, 2
				if (id+i)%2 == 1 {
					fromID, toID = 2, 1
				}
				r1, err := eng.ExecuteSQLInTxn(txn, "ledger", fmt.Sprintf("SELECT bal FROM accts WHERE id = %d;", fromID))
				if err != nil {
					_ = eng.RollbackTxn(txn)
					continue
				}
				r2, err := eng.ExecuteSQLInTxn(txn, "ledger", fmt.Sprintf("SELECT bal FROM accts WHERE id = %d;", toID))
				if err != nil {
					_ = eng.RollbackTxn(txn)
					continue
				}
				b1 := r1.Rows[0][0].(int64)
				b2 := r2.Rows[0][0].(int64)
				if _, err := eng.ExecuteSQLInTxn(txn, "ledger", fmt.Sprintf("UPDATE accts SET bal = %d WHERE id = %d;", b1-10, fromID)); err != nil {
					_ = eng.RollbackTxn(txn)
					continue
				}
				if _, err := eng.ExecuteSQLInTxn(txn, "ledger", fmt.Sprintf("UPDATE accts SET bal = %d WHERE id = %d;", b2+10, toID)); err != nil {
					_ = eng.RollbackTxn(txn)
					continue
				}
				_ = eng.CommitTxn(txn)
			}
		}(w)
	}
	wg.Wait()

	sumRes, err := eng.ExecuteSQL("ledger", "SELECT SUM(bal) AS total FROM accts;")
	if err != nil {
		t.Fatalf("sum check: %v", err)
	}
	if sumRes.Rows[0][0] != int64(2000) {
		t.Fatalf("conservation of money violated! expected 2000, got %v", sumRes.Rows[0][0])
	}
}
