package server

import (
	"net/http"
	"time"

	"github.com/quickdb/quick-db/internal/auth"
	"github.com/quickdb/quick-db/pkg/protocol"
)

const (
	maxQueryHistoryEntries = 500
	maxMetricSamples       = 120
)

func (s *Server) corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-API-Key")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{
		"auth_enabled": s.cfg.AuthEnabled,
		"has_users":    s.authMgr.HasUsers(),
	})
}

func (s *Server) recordQueryHistory(actor, dbName, sqlText, plan string, rowsAffected int, durationMs float64, status, errMsg string) {
	s.historyMu.Lock()
	defer s.historyMu.Unlock()

	s.historySeq++
	entry := protocol.QueryHistoryEntry{
		ID:           s.historySeq,
		Timestamp:    time.Now().UTC(),
		Actor:        actor,
		Database:     dbName,
		SQL:          sqlText,
		Plan:         plan,
		RowsAffected: rowsAffected,
		DurationMs:   durationMs,
		Status:       status,
		Error:        errMsg,
	}
	s.queryHistory = append(s.queryHistory, entry)
	if len(s.queryHistory) > maxQueryHistoryEntries {
		s.queryHistory = s.queryHistory[len(s.queryHistory)-maxQueryHistoryEntries:]
	}
}

func (s *Server) handleQueryHistory(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, "", auth.ActionRead); err != nil {
		writeError(w, err)
		return
	}
	p, hasPrincipal := principalFromContext(r.Context())

	s.historyMu.Lock()
	snapshot := make([]protocol.QueryHistoryEntry, 0, len(s.queryHistory))
	for i := len(s.queryHistory) - 1; i >= 0; i-- {
		entry := s.queryHistory[i]
		if hasPrincipal && p.Role != auth.RoleAdmin {
			if entry.Actor != p.Subject {
				continue
			}
		}
		snapshot = append(snapshot, entry)
	}
	s.historyMu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{"history": snapshot})
}

func (s *Server) handleMonitoring(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, "", auth.ActionRead); err != nil {
		writeError(w, err)
		return
	}

	stats, err := s.engine.Stats()
	if err != nil {
		writeError(w, err)
		return
	}

	reqs := s.reqCount.Load()
	errs := s.errCount.Load()
	avgLat := 0.0
	if reqs > 0 {
		avgLat = (float64(s.totalLatencyUs.Load()) / float64(reqs)) / 1000.0
	}

	current := protocol.HealthResponse{
		Status:       "ok",
		Engine:       "quickdb-core",
		Version:      stats.Version,
		UptimeSec:    stats.Uptime.Seconds(),
		Databases:    stats.Databases,
		TotalTables:  stats.TotalTables,
		TotalRecords: stats.TotalRecords,
		LastLSN:      stats.LastLSN,
		BufferStats: protocol.BufferStats{
			Capacity:  stats.BufferStats.Capacity,
			Size:      stats.BufferStats.Size,
			Hits:      stats.BufferStats.Hits,
			Misses:    stats.BufferStats.Misses,
			Evictions: stats.BufferStats.Evictions,
		},
	}

	sample := protocol.MetricSample{
		Timestamp:    time.Now().UTC(),
		LastLSN:      stats.LastLSN,
		BufferHits:   stats.BufferStats.Hits,
		BufferMisses: stats.BufferStats.Misses,
		BufferSize:   stats.BufferStats.Size,
		TotalRecords: stats.TotalRecords,
		RequestCount: reqs,
		ErrorCount:   errs,
		AvgLatencyMs: avgLat,
	}

	s.metricsMu.Lock()
	s.metricSamples = append(s.metricSamples, sample)
	if len(s.metricSamples) > maxMetricSamples {
		s.metricSamples = s.metricSamples[len(s.metricSamples)-maxMetricSamples:]
	}
	samplesCopy := make([]protocol.MetricSample, len(s.metricSamples))
	copy(samplesCopy, s.metricSamples)
	s.metricsMu.Unlock()

	writeJSON(w, http.StatusOK, protocol.MonitoringResponse{
		Current: current,
		Samples: samplesCopy,
	})
}

func (s *Server) handleStorageUsage(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, "", auth.ActionRead); err != nil {
		writeError(w, err)
		return
	}

	report, err := s.engine.StorageUsage()
	if err != nil {
		writeError(w, err)
		return
	}

	p, hasPrincipal := principalFromContext(r.Context())
	resp := protocol.StorageUsageResponse{
		WALBytes: report.WALBytes,
	}

	var visibleTotal int64 = report.WALBytes
	for _, db := range report.Databases {
		if hasPrincipal && auth.Authorize(p, db.Name, auth.ActionRead) != nil {
			continue
		}
		tables := make([]protocol.TableStorageDTO, len(db.Tables))
		for i, t := range db.Tables {
			tables[i] = protocol.TableStorageDTO{
				Name:        t.Name,
				RecordCount: t.RecordCount,
				DataBytes:   t.DataBytes,
				IndexBytes:  t.IndexBytes,
				TotalBytes:  t.TotalBytes,
			}
		}
		resp.DataBytes += db.DataBytes
		resp.IndexBytes += db.IndexBytes
		visibleTotal += db.TotalBytes
		resp.Databases = append(resp.Databases, protocol.DatabaseStorageDTO{
			Name:       db.Name,
			DataBytes:  db.DataBytes,
			IndexBytes: db.IndexBytes,
			TotalBytes: db.TotalBytes,
			Tables:     tables,
		})
	}
	if !hasPrincipal || p.Role == auth.RoleAdmin {
		resp.TotalBytes = report.TotalBytes
	} else {
		resp.TotalBytes = visibleTotal
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleServerConfig(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, "", auth.ActionRead); err != nil {
		writeError(w, err)
		return
	}
	stats, err := s.engine.Stats()
	if err != nil {
		writeError(w, err)
		return
	}
	nodeRole := s.cfg.NodeRole
	primaryURL := s.cfg.PrimaryURL
	if s.repMgr != nil {
		st := s.repMgr.Status()
		nodeRole = st.Role
		primaryURL = st.PrimaryURL
	}
	writeJSON(w, http.StatusOK, protocol.ServerConfigResponse{
		Host:               s.cfg.Host,
		Port:               s.cfg.Port,
		SyncOnWrite:        s.cfg.SyncOnWrite,
		BufferPoolCapacity: s.cfg.BufferPoolCapacity,
		AuthEnabled:        s.cfg.AuthEnabled,
		TLSEnabled:         s.cfg.TLSCertFile != "" && s.cfg.TLSKeyFile != "",
		RateLimitRPS:       s.cfg.RateLimitRPS,
		RateLimitBurst:     s.cfg.RateLimitBurst,
		LockTimeoutMs:      s.cfg.LockTimeout.Milliseconds(),
		ReadTimeoutMs:      s.cfg.ReadTimeout.Milliseconds(),
		WriteTimeoutMs:     s.cfg.WriteTimeout.Milliseconds(),
		EncryptAtRest:      s.cfg.EncryptAtRest,
		NodeRole:           nodeRole,
		PrimaryURL:         primaryURL,
		Version:            stats.Version,
	})
}

func (s *Server) handleListBackups(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, "", auth.ActionAdmin); err != nil {
		writeError(w, err)
		return
	}
	backups, err := s.engine.ListBackups()
	if err != nil {
		writeError(w, err)
		return
	}
	out := make([]protocol.BackupDTO, len(backups))
	for i, b := range backups {
		out[i] = protocol.BackupDTO{
			ID:        b.ID,
			SizeBytes: b.SizeBytes,
			CreatedAt: b.CreatedAt,
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"backups": out})
}

func (s *Server) handleCreateBackup(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, "", auth.ActionAdmin); err != nil {
		writeError(w, err)
		return
	}
	var req protocol.CreateBackupRequest
	if r.ContentLength > 0 {
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, err)
			return
		}
	}
	info, err := s.engine.CreateBackup(req.Label)
	if err != nil {
		writeError(w, err)
		return
	}
	s.auditLog(r, actorName(r), "backup.create", "", "success", info.ID)
	writeJSON(w, http.StatusCreated, protocol.BackupDTO{
		ID:        info.ID,
		SizeBytes: info.SizeBytes,
		CreatedAt: info.CreatedAt,
	})
}

func (s *Server) handleRestoreBackup(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, "", auth.ActionAdmin); err != nil {
		writeError(w, err)
		return
	}
	if err := s.ensureWritable(); err != nil {
		writeError(w, err)
		return
	}
	id := r.PathValue("id")
	if err := s.engine.RestoreBackup(id); err != nil {
		writeError(w, err)
		return
	}
	s.auditLog(r, actorName(r), "backup.restore", "", "success", id)
	writeJSON(w, http.StatusOK, map[string]string{
		"status": "restored",
		"backup": id,
	})
}
