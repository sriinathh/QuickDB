package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/sonadb/sona-db/internal/auth"
	"github.com/sonadb/sona-db/internal/query"
	"github.com/sonadb/sona-db/internal/replication"
	"github.com/sonadb/sona-db/internal/security"
	sonaerr "github.com/sonadb/sona-db/pkg/errors"
	"github.com/sonadb/sona-db/pkg/protocol"
)

// ReplicationManager returns the server's primary/replica replication coordinator.
func (s *Server) ReplicationManager() *replication.Manager {
	return s.repMgr
}

func (s *Server) ensureWritable() error {
	if s.repMgr != nil && s.repMgr.IsReadOnly() {
		return sonaerr.Wrap(sonaerr.CodeReadOnly, "node is running as a read-only replica; promote to primary before writing", sonaerr.ErrReadOnlyReplica)
	}
	return nil
}

func (s *Server) handlePrepareSQL(w http.ResponseWriter, r *http.Request) {
	var req protocol.PrepareSQLRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, err)
		return
	}
	if strings.TrimSpace(req.SQL) == "" {
		writeError(w, sonaerr.Wrap(sonaerr.CodeInvalidInput, "sql statement is required", sonaerr.ErrInvalidInput))
		return
	}

	// Check permission to inspect the target database before caching AST.
	stmt, err := query.Parse(req.SQL)
	if err != nil {
		writeError(w, err)
		return
	}
	requiredAction, targetDB := classifySQLAction(stmt, req.Database)
	if err := s.authorize(r, targetDB, requiredAction); err != nil {
		// Allow preparing write statements on primary/standalone, or preparing reads on any node.
		writeError(w, err)
		return
	}

	ps, err := s.engine.PrepareSQL(req.Database, req.SQL)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, protocol.PrepareSQLResponse{
		ID:       ps.ID,
		Database: ps.Database,
		SQL:      ps.SQL,
	})
}

func (s *Server) handleExecutePrepared(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ps, ok := s.engine.GetPrepared(id)
	if !ok {
		writeError(w, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("prepared statement %q not found", id), sonaerr.ErrNotFound))
		return
	}

	var req protocol.ExecutePreparedRequest
	if r.ContentLength > 0 {
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, err)
			return
		}
	}

	requiredAction, targetDB := classifySQLAction(ps.Stmt, ps.Database)
	if err := s.authorize(r, targetDB, requiredAction); err != nil {
		writeError(w, err)
		return
	}
	if requiredAction == auth.ActionAdmin {
		if err := s.ensureWritable(); err != nil {
			writeError(w, err)
			return
		}
	}

	res, err := s.engine.ExecutePrepared(id, req.Params)
	if err != nil {
		s.recordQueryHistory(actorName(r), ps.Database, ps.SQL, "", 0, 0, "error", err.Error())
		writeError(w, err)
		return
	}
	s.recordQueryHistory(actorName(r), ps.Database, ps.SQL, res.Plan, res.RowsAffected, res.DurationMs, "ok", "")

	writeJSON(w, http.StatusOK, protocol.SQLQueryResponse{
		Columns:      res.Columns,
		Rows:         res.Rows,
		RowsAffected: res.RowsAffected,
		Plan:         res.Plan,
		Message:      res.Message,
		DurationMs:   res.DurationMs,
	})
}

func (s *Server) handleDeletePrepared(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, "", auth.ActionRead); err != nil {
		writeError(w, err)
		return
	}
	id := r.PathValue("id")
	if err := s.engine.ClosePrepared(id); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"status": "closed",
		"id":     id,
	})
}

func (s *Server) handleReplicationStatus(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, "", auth.ActionRead); err != nil {
		writeError(w, err)
		return
	}
	st := s.repMgr.Status()
	writeJSON(w, http.StatusOK, protocol.ReplicationStatusResponse{
		Role:              st.Role,
		PrimaryURL:        st.PrimaryURL,
		AppliedLSN:        st.AppliedLSN,
		LocalLastLSN:      st.LocalLastLSN,
		LastSyncAt:        st.LastSyncAt,
		LastError:         st.LastError,
		ReplicaHeartbeats: st.ReplicaHeartbeats,
	})
}

func (s *Server) handleReplicationWAL(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, "", auth.ActionRead); err != nil {
		writeError(w, err)
		return
	}
	var sinceLSN uint64
	if raw := strings.TrimSpace(r.URL.Query().Get("since")); raw != "" {
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			writeError(w, sonaerr.Wrap(sonaerr.CodeInvalidInput, "invalid since LSN parameter", sonaerr.ErrInvalidInput))
			return
		}
		sinceLSN = v
	}

	entries, lastLSN, err := s.engine.WALEntriesSince(sinceLSN)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, protocol.ReplicationWALResponse{
		LastLSN: lastLSN,
		Count:   len(entries),
		Entries: entries,
	})
}

func (s *Server) handleReplicationPromote(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, "", auth.ActionAdmin); err != nil {
		writeError(w, err)
		return
	}
	prevRole, appliedLSN, err := s.repMgr.Promote()
	if err != nil {
		writeError(w, err)
		return
	}
	s.auditLog(r, actorName(r), "replication.promote", "", "success", fmt.Sprintf("from=%s lsn=%d", prevRole, appliedLSN))
	writeJSON(w, http.StatusOK, protocol.ReplicationPromoteResponse{
		PreviousRole: prevRole,
		CurrentRole:  replication.RolePrimary,
		AppliedLSN:   appliedLSN,
		Message:      "node promoted to writable primary",
	})
}

func (s *Server) handleReplicationHeartbeat(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, "", auth.ActionRead); err != nil {
		writeError(w, err)
		return
	}
	var req protocol.ReplicationHeartbeatRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, err)
		return
	}
	s.repMgr.RecordHeartbeat(req.ReplicaID, req.AppliedLSN)
	writeJSON(w, http.StatusOK, map[string]any{
		"status":      "ok",
		"replica_id":  req.ReplicaID,
		"applied_lsn": req.AppliedLSN,
	})
}

func (s *Server) handleListPrepared(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, "", auth.ActionRead); err != nil {
		writeError(w, err)
		return
	}
	list := s.engine.ListPrepared()
	out := make([]protocol.PrepareSQLResponse, 0, len(list))
	for _, ps := range list {
		out = append(out, protocol.PrepareSQLResponse{
			ID:       ps.ID,
			Database: ps.Database,
			SQL:      ps.SQL,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"prepared": out})
}

func (s *Server) handleListTxns(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, "", auth.ActionRead); err != nil {
		writeError(w, err)
		return
	}
	txns := s.engine.ListActiveTxns()
	out := make([]protocol.TxnResponse, 0, len(txns))
	for _, txn := range txns {
		out = append(out, protocol.TxnResponse{
			TransactionID:  txn.ID,
			IsolationLevel: string(txn.Isolation),
			State:          string(txn.State),
			CreatedAt:      txn.CreatedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"transactions": out})
}

func (s *Server) handleListAuditEvents(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, "", auth.ActionAdmin); err != nil {
		writeError(w, err)
		return
	}
	limit := 100
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 1000 {
			limit = n
		}
	}
	events, err := security.ReadAuditEvents(filepath.Join(s.cfg.DataDir, "logs", "audit.log"), limit)
	if err != nil {
		writeError(w, sonaerr.Wrap(sonaerr.CodeInternal, "failed to read audit log", err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events})
}

func (s *Server) handleTelemetryStream(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, "", auth.ActionRead); err != nil {
		writeError(w, err)
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	emit := func() bool {
		st, err := s.engine.Stats()
		if err != nil {
			return false
		}
		rep := s.repMgr.Status()
		s.historyMu.Lock()
		histCount := len(s.queryHistory)
		var latestHist []protocol.QueryHistoryEntry
		if histCount > 0 {
			limit := histCount
			if limit > 6 {
				limit = 6
			}
			latestHist = append([]protocol.QueryHistoryEntry(nil), s.queryHistory[:limit]...)
		}
		s.historyMu.Unlock()

		payload, err := json.Marshal(map[string]any{
			"timestamp": time.Now().UTC(),
			"health": protocol.HealthResponse{
				Status:       "ok",
				Engine:       "sona-core",
				Version:      st.Version,
				UptimeSec:    st.Uptime.Seconds(),
				Databases:    st.Databases,
				TotalTables:  st.TotalTables,
				TotalRecords: st.TotalRecords,
				LastLSN:      st.LastLSN,
				BufferStats: protocol.BufferStats{
					Capacity:  st.BufferStats.Capacity,
					Size:      st.BufferStats.Size,
					Hits:      st.BufferStats.Hits,
					Misses:    st.BufferStats.Misses,
					Evictions: st.BufferStats.Evictions,
				},
			},
			"replication":    rep,
			"active_txns":    len(s.engine.ListActiveTxns()),
			"prepared_count": len(s.engine.ListPrepared()),
			"recent_history": latestHist,
		})
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: telemetry\ndata: %s\n\n", payload); err != nil {
			return false
		}
		if err := rc.Flush(); err != nil {
			return false
		}
		return true
	}

	if !emit() {
		return
	}

	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if !emit() {
				return
			}
		}
	}
}

func (s *Server) handleStudioUI(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeError(w, sonaerr.Wrap(sonaerr.CodeNotFound, "API endpoint not found", sonaerr.ErrNotFound))
		return
	}

	studioDir := strings.TrimSpace(s.cfg.StudioDir)
	if studioDir == "" {
		if _, err := os.Stat(filepath.Join("dashboard", "dist", "index.html")); err == nil {
			studioDir = filepath.Join("dashboard", "dist")
		}
	}
	if studioDir == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"service": "SONA DB",
			"status":  "running",
			"hint":    "Build dashboard/dist or pass -studio-dir to serve SONA Studio directly",
		})
		return
	}

	rel := strings.TrimPrefix(filepath.Clean(r.URL.Path), string(filepath.Separator))
	if rel == "." || rel == "" {
		rel = "index.html"
	}
	if strings.Contains(rel, "..") {
		writeError(w, sonaerr.Wrap(sonaerr.CodeForbidden, "invalid asset path", sonaerr.ErrForbidden))
		return
	}

	target := filepath.Join(studioDir, rel)
	info, err := os.Stat(target)
	if err != nil || info.IsDir() {
		target = filepath.Join(studioDir, "index.html")
	}
	http.ServeFile(w, r, target)
}

func (s *Server) handleDatabaseOverview(w http.ResponseWriter, r *http.Request) {
	dbName := r.PathValue("db")
	if err := s.authorize(r, dbName, auth.ActionRead); err != nil {
		writeError(w, err)
		return
	}
	tables, err := s.engine.ListTables(dbName)
	if err != nil {
		writeError(w, err)
		return
	}

	type overviewTable struct {
		Name        string                     `json:"name"`
		Kind        string                     `json:"kind"`
		RecordCount int                        `json:"record_count"`
		PrimaryKey  string                     `json:"primary_key,omitempty"`
		Columns     []protocol.ColumnSchemaDTO `json:"columns"`
		ForeignKeys []protocol.ForeignKeyDTO   `json:"foreign_keys,omitempty"`
		Indexes     []protocol.IndexResponse   `json:"indexes"`
	}

	out := make([]overviewTable, 0, len(tables))
	for _, t := range tables {
		ot := overviewTable{
			Name:        t.Name,
			Kind:        "kv",
			RecordCount: t.RecordCount,
			Columns:     []protocol.ColumnSchemaDTO{},
			Indexes:     []protocol.IndexResponse{},
		}
		if ts, ok := s.engine.GetTableSchema(dbName, t.Name); ok {
			ot.Kind = "sql"
			ot.PrimaryKey = ts.PrimaryKey
			ot.Columns = make([]protocol.ColumnSchemaDTO, len(ts.Columns))
			for i, c := range ts.Columns {
				ot.Columns[i] = protocol.ColumnSchemaDTO{
					Name:       c.Name,
					Type:       string(c.Type),
					PrimaryKey: c.PrimaryKey,
					NotNull:    c.NotNull,
					Unique:     c.Unique,
					RefTable:   c.RefTable,
					RefColumn:  c.RefColumn,
				}
			}
			for _, fk := range ts.ForeignKeys {
				ot.ForeignKeys = append(ot.ForeignKeys, protocol.ForeignKeyDTO{
					Column:    fk.Column,
					RefTable:  fk.RefTable,
					RefColumn: fk.RefColumn,
				})
			}
			if idxs, iErr := s.engine.ListIndexes(dbName, t.Name); iErr == nil {
				for _, idx := range idxs {
					ot.Indexes = append(ot.Indexes, protocol.IndexResponse{
						Name:    idx.Name,
						Table:   idx.Table,
						Column:  idx.Column,
						Unique:  idx.Unique,
						Primary: idx.Primary,
					})
				}
			}
		}
		out = append(out, ot)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"database": dbName,
		"tables":   out,
	})
}

func (s *Server) handleExportDatabase(w http.ResponseWriter, r *http.Request) {
	dbName := r.PathValue("db")
	if err := s.authorize(r, dbName, auth.ActionRead); err != nil {
		writeError(w, err)
		return
	}
	tables, err := s.engine.ListTables(dbName)
	if err != nil {
		writeError(w, err)
		return
	}

	exportTables := make(map[string]any, len(tables))
	for _, t := range tables {
		recs, scanErr := s.engine.Scan(dbName, t.Name)
		if scanErr != nil {
			writeError(w, scanErr)
			return
		}
		ts, hasSchema := s.engine.GetTableSchema(dbName, t.Name)
		rows := make([]protocol.RecordResponse, 0, len(recs))
		for _, rec := range recs {
			rows = append(rows, toRecordResponseWithSchema(dbName, t.Name, rec, hasSchema, ts))
		}
		entry := map[string]any{
			"kind":         "kv",
			"record_count": len(rows),
			"records":      rows,
		}
		if hasSchema {
			entry["kind"] = "sql"
			entry["schema"] = ts
		}
		exportTables[t.Name] = entry
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"database":    dbName,
		"exported_at": time.Now().UTC(),
		"tables":      exportTables,
	})
}
