package replication

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/quickdb/quick-db/internal/engine"
	"github.com/quickdb/quick-db/internal/wal"
	qdberr "github.com/quickdb/quick-db/pkg/errors"
)

const (
	RoleStandalone = "standalone"
	RolePrimary    = "primary"
	RoleReplica    = "replica"
)

// Status describes current replication and high-availability state for a node.
type Status struct {
	Role              string            `json:"role"`
	PrimaryURL        string            `json:"primary_url,omitempty"`
	AppliedLSN        uint64            `json:"applied_lsn"`
	LocalLastLSN      uint64            `json:"local_last_lsn"`
	LastSyncAt        *time.Time        `json:"last_sync_at,omitempty"`
	LastError         string            `json:"last_error,omitempty"`
	ReplicaHeartbeats map[string]string `json:"replica_heartbeats,omitempty"`
}

// Manager coordinates primary WAL streaming, replica synchronization, read-only enforcement, and promotion.
type Manager struct {
	mu                sync.RWMutex
	nodeID            string
	role              string
	primaryURL        string
	interval          time.Duration
	eng               *engine.Engine
	httpClient        *http.Client
	appliedLSN        uint64
	lastSyncAt        *time.Time
	lastError         string
	replicaHeartbeats map[string]string

	stopOnce sync.Once
	stopCh   chan struct{}
	wg       sync.WaitGroup
}

type walStreamEnvelope struct {
	LastLSN uint64      `json:"last_lsn"`
	Count   int         `json:"count"`
	Entries []wal.Entry `json:"entries"`
}

// NewManager creates a replication manager configured for standalone, primary, or replica mode.
func NewManager(role, primaryURL string, interval time.Duration, eng *engine.Engine) *Manager {
	normRole := strings.ToLower(strings.TrimSpace(role))
	if normRole == "" {
		normRole = RoleStandalone
	}
	if interval <= 0 {
		interval = time.Second
	}
	host, _ := os.Hostname()
	if host == "" {
		host = "node"
	}
	var applied uint64
	if eng != nil {
		if st, err := eng.Stats(); err == nil {
			applied = st.LastLSN
		}
	}
	return &Manager{
		nodeID:            fmt.Sprintf("%s-%d", host, time.Now().UnixNano()%100000),
		role:              normRole,
		primaryURL:        strings.TrimRight(strings.TrimSpace(primaryURL), "/"),
		interval:          interval,
		eng:               eng,
		httpClient:        &http.Client{Timeout: 5 * time.Second},
		appliedLSN:        applied,
		replicaHeartbeats: make(map[string]string),
		stopCh:            make(chan struct{}),
	}
}

// SetHTTPClient overrides the HTTP client used to pull WAL updates (useful for TLS or custom transports).
func (m *Manager) SetHTTPClient(client *http.Client) {
	if client == nil {
		return
	}
	m.mu.Lock()
	m.httpClient = client
	m.mu.Unlock()
}

// Start launches the background WAL pull loop when configured in replica mode.
func (m *Manager) Start() {
	m.mu.RLock()
	shouldRun := m.role == RoleReplica && m.primaryURL != ""
	interval := m.interval
	m.mu.RUnlock()

	if !shouldRun {
		return
	}

	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, _ = m.SyncOnce(ctx)
		cancel()

		for {
			select {
			case <-m.stopCh:
				return
			case <-ticker.C:
				m.mu.RLock()
				isRep := m.role == RoleReplica
				m.mu.RUnlock()
				if !isRep {
					return
				}
				syncCtx, syncCancel := context.WithTimeout(context.Background(), 5*time.Second)
				_, _ = m.SyncOnce(syncCtx)
				syncCancel()
			}
		}
	}()
}

// Stop shuts down background replication goroutines cleanly.
func (m *Manager) Stop() {
	m.stopOnce.Do(func() {
		close(m.stopCh)
	})
	m.wg.Wait()
}

// IsReadOnly reports whether this node currently rejects direct client writes because it is a replica.
func (m *Manager) IsReadOnly() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.role == RoleReplica
}

// Promote transitions a replica node into a writable primary node.
func (m *Manager) Promote() (previousRole string, appliedLSN uint64, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.role == RolePrimary {
		return RolePrimary, m.appliedLSN, nil
	}
	previousRole = m.role
	m.role = RolePrimary
	m.primaryURL = ""
	if m.eng != nil {
		if st, stErr := m.eng.Stats(); stErr == nil && st.LastLSN > m.appliedLSN {
			m.appliedLSN = st.LastLSN
		}
	}
	appliedLSN = m.appliedLSN
	return previousRole, appliedLSN, nil
}

// RecordHeartbeat records a replica's latest sync LSN and timestamp on the primary.
func (m *Manager) RecordHeartbeat(replicaID string, appliedLSN uint64) {
	if strings.TrimSpace(replicaID) == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.replicaHeartbeats == nil {
		m.replicaHeartbeats = make(map[string]string)
	}
	m.replicaHeartbeats[replicaID] = fmt.Sprintf("lsn=%d at=%s", appliedLSN, time.Now().UTC().Format(time.RFC3339))
}

// Status returns a point-in-time snapshot of replication status.
func (m *Manager) Status() Status {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var localLSN uint64
	if m.eng != nil {
		if st, err := m.eng.Stats(); err == nil {
			localLSN = st.LastLSN
		}
	}
	var syncCopy *time.Time
	if m.lastSyncAt != nil {
		t := *m.lastSyncAt
		syncCopy = &t
	}
	hbCopy := make(map[string]string, len(m.replicaHeartbeats))
	for k, v := range m.replicaHeartbeats {
		hbCopy[k] = v
	}

	return Status{
		Role:              m.role,
		PrimaryURL:        m.primaryURL,
		AppliedLSN:        m.appliedLSN,
		LocalLastLSN:      localLSN,
		LastSyncAt:        syncCopy,
		LastError:         m.lastError,
		ReplicaHeartbeats: hbCopy,
	}
}

// SyncOnce pulls new WAL entries from the configured primary node and applies them locally.
func (m *Manager) SyncOnce(ctx context.Context) (int, error) {
	m.mu.RLock()
	role := m.role
	primaryURL := m.primaryURL
	sinceLSN := m.appliedLSN
	client := m.httpClient
	nodeID := m.nodeID
	m.mu.RUnlock()

	if role != RoleReplica {
		return 0, nil
	}
	if primaryURL == "" {
		err := qdberr.Wrap(qdberr.CodeInvalidInput, "replica primary_url is not configured", qdberr.ErrInvalidInput)
		m.setLastError(err.Error())
		return 0, err
	}

	endpoint := fmt.Sprintf("%s/api/v1/replication/wal?since=%d", primaryURL, sinceLSN)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		m.setLastError(err.Error())
		return 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		m.setLastError(err.Error())
		return 0, err
	}
	body, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if readErr != nil {
		m.setLastError(readErr.Error())
		return 0, readErr
	}
	if resp.StatusCode != http.StatusOK {
		err := fmt.Errorf("replication fetch returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		m.setLastError(err.Error())
		return 0, err
	}

	var env walStreamEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		m.setLastError(err.Error())
		return 0, err
	}

	appliedLSN := sinceLSN
	if len(env.Entries) > 0 {
		newLSN, err := m.eng.ApplyReplicatedWAL(env.Entries)
		if err != nil {
			m.setLastError(err.Error())
			return 0, err
		}
		if newLSN > appliedLSN {
			appliedLSN = newLSN
		}
	}

	now := time.Now().UTC()
	m.mu.Lock()
	if appliedLSN > m.appliedLSN {
		m.appliedLSN = appliedLSN
	}
	m.lastSyncAt = &now
	m.lastError = ""
	m.mu.Unlock()

	// Send best-effort heartbeat back to primary.
	hbPayload, _ := json.Marshal(map[string]any{
		"replica_id":  nodeID,
		"applied_lsn": appliedLSN,
	})
	if hbReq, err := http.NewRequestWithContext(ctx, http.MethodPost, primaryURL+"/api/v1/replication/heartbeat", bytes.NewReader(hbPayload)); err == nil {
		hbReq.Header.Set("Content-Type", "application/json")
		if hbResp, err := client.Do(hbReq); err == nil {
			_ = hbResp.Body.Close()
		}
	}

	return len(env.Entries), nil
}

func (m *Manager) setLastError(msg string) {
	m.mu.Lock()
	m.lastError = msg
	m.mu.Unlock()
}
