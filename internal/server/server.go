package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sonadb/sona-db/internal/auth"
	"github.com/sonadb/sona-db/internal/cloud"
	"github.com/sonadb/sona-db/internal/engine"
	"github.com/sonadb/sona-db/internal/query"
	"github.com/sonadb/sona-db/internal/replication"
	"github.com/sonadb/sona-db/internal/schema"
	"github.com/sonadb/sona-db/internal/security"
	"github.com/sonadb/sona-db/internal/storage"
	"github.com/sonadb/sona-db/internal/transaction"
	"github.com/sonadb/sona-db/internal/wire"
	"github.com/sonadb/sona-db/pkg/config"
	sonaerr "github.com/sonadb/sona-db/pkg/errors"
	"github.com/sonadb/sona-db/pkg/protocol"
)

const maxRequestBodyBytes = 10 << 20 // 10 MiB

type ctxKey string

const principalCtxKey ctxKey = "sona_principal"

// Server exposes the SONA DB Core Engine over an authenticated, rate-limited HTTP/JSON REST API.
type Server struct {
	cfg         config.Config
	engine      *engine.Engine
	authMgr     *auth.Manager
	cloudMgr    *cloud.Manager
	repMgr      *replication.Manager
	wireServer  *wire.Server
	rateLimiter *security.RateLimiter
	audit       *security.AuditLogger
	logger      *slog.Logger
	httpServer  *http.Server
	listener    net.Listener

	txnMu     sync.Mutex
	txnOwners map[uint64]string

	historyMu    sync.Mutex
	historySeq   uint64
	queryHistory []protocol.QueryHistoryEntry

	reqCount       atomic.Uint64
	errCount       atomic.Uint64
	totalLatencyUs atomic.Uint64
	metricsMu      sync.Mutex
	metricSamples  []protocol.MetricSample
}

// New creates a configured SONA DB Server bound to the provided engine.
func New(cfg config.Config, eng *engine.Engine, logger *slog.Logger) (*Server, error) {
	if eng == nil {
		return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, "engine must not be nil", sonaerr.ErrInvalidInput)
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}

	authMgr, err := auth.Open(cfg.DataDir, cfg.AuthSecret, cfg.TokenTTL)
	if err != nil {
		return nil, err
	}
	cloudMgr, err := cloud.Open(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	auditLog, err := security.OpenAuditLogger(filepath.Join(cfg.DataDir, "logs", "audit.log"))
	if err != nil {
		return nil, sonaerr.Wrap(sonaerr.CodeInternal, "failed to open audit logger", err)
	}

	repMgr := replication.NewManager(cfg.NodeRole, cfg.PrimaryURL, cfg.ReplicationInterval, eng)
	wireSrv := wire.NewServer(eng, authMgr, repMgr, cfg.AuthEnabled, logger)

	s := &Server{
		cfg:         cfg,
		engine:      eng,
		authMgr:     authMgr,
		cloudMgr:    cloudMgr,
		repMgr:      repMgr,
		wireServer:  wireSrv,
		rateLimiter: security.NewRateLimiter(cfg.RateLimitRPS, cfg.RateLimitBurst),
		audit:       auditLog,
		logger:      logger,
		txnOwners:   make(map[uint64]string),
	}

	s.httpServer = &http.Server{
		Addr:         cfg.Address(),
		Handler:      s.Handler(),
		ReadTimeout:  cfg.ReadTimeout,
		WriteTimeout: cfg.WriteTimeout,
	}

	return s, nil
}

// AuthManager returns the server's authentication and RBAC manager.
func (s *Server) AuthManager() *auth.Manager {
	return s.authMgr
}

// Handler builds the HTTP router wrapped with security, rate-limit, auth, logging, and recovery middleware.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Public / Health / Auth endpoints
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /readyz", s.handleHealth)
	mux.HandleFunc("GET /api/v1/auth/status", s.handleAuthStatus)
	mux.HandleFunc("POST /api/v1/auth/bootstrap", s.handleBootstrapAdmin)
	mux.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	mux.HandleFunc("GET /api/v1/auth/me", s.handleMe)

	// User & API Key Management
	mux.HandleFunc("GET /api/v1/users", s.handleListUsers)
	mux.HandleFunc("POST /api/v1/users", s.handleCreateUser)
	mux.HandleFunc("DELETE /api/v1/users/{username}", s.handleDeleteUser)
	mux.HandleFunc("GET /api/v1/api-keys", s.handleListAPIKeys)
	mux.HandleFunc("POST /api/v1/api-keys", s.handleCreateAPIKey)
	mux.HandleFunc("DELETE /api/v1/api-keys/{id}", s.handleRevokeAPIKey)

	// Databases, Tables, Records, Schemas, Indexes
	mux.HandleFunc("GET /api/v1/databases", s.handleListDatabases)
	mux.HandleFunc("POST /api/v1/databases", s.handleCreateDatabase)
	mux.HandleFunc("DELETE /api/v1/databases/{db}", s.handleDropDatabase)
	mux.HandleFunc("GET /api/v1/databases/{db}/overview", s.handleDatabaseOverview)
	mux.HandleFunc("GET /api/v1/databases/{db}/export", s.handleExportDatabase)

	mux.HandleFunc("GET /api/v1/databases/{db}/tables", s.handleListTables)
	mux.HandleFunc("POST /api/v1/databases/{db}/tables", s.handleCreateTable)
	mux.HandleFunc("DELETE /api/v1/databases/{db}/tables/{table}", s.handleDropTable)

	mux.HandleFunc("GET /api/v1/databases/{db}/tables/{table}/records", s.handleScanRecords)
	mux.HandleFunc("POST /api/v1/databases/{db}/tables/{table}/records", s.handleInsertRecord)
	mux.HandleFunc("GET /api/v1/databases/{db}/tables/{table}/records/{key}", s.handleGetRecord)
	mux.HandleFunc("PUT /api/v1/databases/{db}/tables/{table}/records/{key}", s.handleUpdateRecord)
	mux.HandleFunc("DELETE /api/v1/databases/{db}/tables/{table}/records/{key}", s.handleDeleteRecord)
	mux.HandleFunc("POST /api/v1/databases/{db}/tables/{table}/compact", s.handleCompactTable)
	mux.HandleFunc("GET /api/v1/databases/{db}/tables/{table}/schema", s.handleGetTableSchema)
	mux.HandleFunc("GET /api/v1/databases/{db}/tables/{table}/indexes", s.handleListIndexes)
	mux.HandleFunc("POST /api/v1/databases/{db}/tables/{table}/indexes", s.handleCreateIndex)
	mux.HandleFunc("DELETE /api/v1/databases/{db}/tables/{table}/indexes/{index}", s.handleDropIndex)

	// SQL Query Endpoints
	mux.HandleFunc("POST /api/v1/query", s.handleSQLQuery)
	mux.HandleFunc("POST /api/v1/databases/{db}/query", s.handleDatabaseSQLQuery)
	mux.HandleFunc("GET /api/v1/query/history", s.handleQueryHistory)

	// Prepared Statement Endpoints
	mux.HandleFunc("GET /api/v1/prepared", s.handleListPrepared)
	mux.HandleFunc("POST /api/v1/prepared", s.handlePrepareSQL)
	mux.HandleFunc("POST /api/v1/prepared/{id}/execute", s.handleExecutePrepared)
	mux.HandleFunc("DELETE /api/v1/prepared/{id}", s.handleDeletePrepared)

	// Replication & High Availability Endpoints
	mux.HandleFunc("GET /api/v1/replication/status", s.handleReplicationStatus)
	mux.HandleFunc("GET /api/v1/replication/wal", s.handleReplicationWAL)
	mux.HandleFunc("POST /api/v1/replication/promote", s.handleReplicationPromote)
	mux.HandleFunc("POST /api/v1/replication/heartbeat", s.handleReplicationHeartbeat)

	// Transaction Endpoints
	mux.HandleFunc("GET /api/v1/transactions", s.handleListTxns)
	mux.HandleFunc("POST /api/v1/transactions", s.handleBeginTxn)
	mux.HandleFunc("POST /api/v1/transactions/{id}/query", s.handleTxnSQLQuery)
	mux.HandleFunc("POST /api/v1/transactions/{id}/commit", s.handleCommitTxn)
	mux.HandleFunc("POST /api/v1/transactions/{id}/rollback", s.handleRollbackTxn)

	// Admin, Monitoring, Storage, Backup, Audit & Live Stream Endpoints
	mux.HandleFunc("POST /api/v1/admin/checkpoint", s.handleCheckpoint)
	mux.HandleFunc("GET /api/v1/admin/integrity", s.handleIntegrity)
	mux.HandleFunc("GET /api/v1/admin/monitoring", s.handleMonitoring)
	mux.HandleFunc("GET /api/v1/admin/storage", s.handleStorageUsage)
	mux.HandleFunc("GET /api/v1/admin/config", s.handleServerConfig)
	mux.HandleFunc("GET /api/v1/admin/audit", s.handleListAuditEvents)
	mux.HandleFunc("GET /api/v1/stream", s.handleTelemetryStream)
	mux.HandleFunc("GET /api/v1/admin/backups", s.handleListBackups)
	mux.HandleFunc("POST /api/v1/admin/backups", s.handleCreateBackup)
	mux.HandleFunc("POST /api/v1/admin/backups/{id}/restore", s.handleRestoreBackup)

	// SONA Cloud Control Plane Endpoints
	mux.HandleFunc("GET /api/v1/cloud/plans", s.handleCloudPlans)
	mux.HandleFunc("POST /api/v1/cloud/register", s.handleCloudRegister)
	mux.HandleFunc("GET /api/v1/cloud/orgs", s.handleListOrgs)
	mux.HandleFunc("POST /api/v1/cloud/orgs", s.handleCreateOrg)
	mux.HandleFunc("GET /api/v1/cloud/orgs/{org}", s.handleGetOrg)
	mux.HandleFunc("POST /api/v1/cloud/orgs/{org}/databases", s.handleCreateOrgDatabase)
	mux.HandleFunc("DELETE /api/v1/cloud/orgs/{org}/databases/{db}", s.handleDropOrgDatabase)
	mux.HandleFunc("POST /api/v1/cloud/orgs/{org}/subscription", s.handleUpdateOrgSubscription)
	mux.HandleFunc("GET /api/v1/cloud/orgs/{org}/usage", s.handleOrgUsage)
	mux.HandleFunc("GET /api/v1/cloud/orgs/{org}/invoices", s.handleListOrgInvoices)
	mux.HandleFunc("POST /api/v1/cloud/orgs/{org}/invoices/generate", s.handleGenerateOrgInvoice)

	// Embedded/Static SONA Studio UI fallback
	mux.HandleFunc("GET /", s.handleStudioUI)

	return s.recoverMiddleware(s.corsMiddleware(s.rateLimitMiddleware(s.loggingMiddleware(s.authMiddleware(mux)))))
}

// Start binds the TCP listener and begins serving HTTP (or HTTPS when TLS is configured).
func (s *Server) Start() error {
	ln, err := net.Listen("tcp", s.cfg.Address())
	if err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, fmt.Sprintf("failed to listen on %s", s.cfg.Address()), err)
	}
	s.listener = ln
	if s.repMgr != nil {
		s.repMgr.Start()
	}
	if s.cfg.WirePort > 0 && s.wireServer != nil {
		if err := s.wireServer.Start(s.cfg.WireAddress()); err != nil {
			_ = ln.Close()
			if s.repMgr != nil {
				s.repMgr.Stop()
			}
			return err
		}
	}
	tlsEnabled := s.cfg.TLSCertFile != "" && s.cfg.TLSKeyFile != ""
	s.logger.Info("sona-server listening", "address", ln.Addr().String(), "tls", tlsEnabled, "auth", s.cfg.AuthEnabled)

	go func() {
		var serveErr error
		if tlsEnabled {
			serveErr = s.httpServer.ServeTLS(ln, s.cfg.TLSCertFile, s.cfg.TLSKeyFile)
		} else {
			serveErr = s.httpServer.Serve(ln)
		}
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			s.logger.Error("http server stopped unexpectedly", "error", serveErr)
		}
	}()
	return nil
}

// Addr returns the bound listener address.
func (s *Server) Addr() string {
	if s.listener != nil {
		return s.listener.Addr().String()
	}
	return s.cfg.Address()
}

// ServeWireConn handles a single SWP1 binary wire connection directly (useful for custom listeners or net.Pipe tests).
func (s *Server) ServeWireConn(ctx context.Context, conn net.Conn) {
	if s.wireServer != nil {
		s.wireServer.ServeConn(ctx, conn)
	}
}

// Shutdown gracefully drains HTTP connections, stops replication loops, wire server, and closes the audit log.
func (s *Server) Shutdown(ctx context.Context) error {
	if s.repMgr != nil {
		s.repMgr.Stop()
	}
	if s.wireServer != nil {
		_ = s.wireServer.Shutdown(ctx)
	}
	err := s.httpServer.Shutdown(ctx)
	if s.audit != nil {
		_ = s.audit.Close()
	}
	return err
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	stats, err := s.engine.Stats()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, protocol.HealthResponse{
		Status:       "ok",
		Engine:       "sona-core",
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
	})
}

func (s *Server) handleBootstrapAdmin(w http.ResponseWriter, r *http.Request) {
	var req protocol.BootstrapAdminRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, err)
		return
	}
	u, err := s.authMgr.BootstrapAdmin(req.Username, req.Password)
	if err != nil {
		s.auditLog(r, req.Username, "auth.bootstrap", "", "denied", err.Error())
		writeError(w, err)
		return
	}
	s.auditLog(r, u.Username, "auth.bootstrap", "", "success", "")
	writeJSON(w, http.StatusCreated, protocol.UserResponse{
		Username:         u.Username,
		Role:             string(u.Role),
		AllowedDatabases: u.AllowedDatabases,
		CreatedAt:        u.CreatedAt,
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req protocol.LoginRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, err)
		return
	}
	p, token, err := s.authMgr.AuthenticatePassword(req.Username, req.Password)
	if err != nil {
		s.auditLog(r, req.Username, "auth.login", "", "denied", "invalid credentials")
		writeError(w, err)
		return
	}
	s.auditLog(r, p.Subject, "auth.login", "", "success", "")
	writeJSON(w, http.StatusOK, protocol.LoginResponse{
		Token:            token,
		TokenType:        "Bearer",
		Username:         p.Subject,
		Role:             string(p.Role),
		AllowedDatabases: p.AllowedDatabases,
	})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	p, ok := principalFromContext(r.Context())
	if !ok {
		writeError(w, sonaerr.Wrap(sonaerr.CodeUnauthorized, "authentication required", sonaerr.ErrUnauthorized))
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, "", auth.ActionAdmin); err != nil {
		writeError(w, err)
		return
	}
	users := s.authMgr.ListUsers()
	out := make([]protocol.UserResponse, len(users))
	for i, u := range users {
		out[i] = protocol.UserResponse{
			Username:         u.Username,
			Role:             string(u.Role),
			AllowedDatabases: u.AllowedDatabases,
			Disabled:         u.Disabled,
			CreatedAt:        u.CreatedAt,
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": out})
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, "", auth.ActionAdmin); err != nil {
		writeError(w, err)
		return
	}
	var req protocol.CreateUserRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, err)
		return
	}
	role, err := auth.ParseRole(req.Role)
	if err != nil {
		writeError(w, err)
		return
	}
	u, err := s.authMgr.CreateUser(req.Username, req.Password, role, req.AllowedDatabases)
	if err != nil {
		writeError(w, err)
		return
	}
	s.auditLog(r, actorName(r), "user.create", "", "success", u.Username)
	writeJSON(w, http.StatusCreated, protocol.UserResponse{
		Username:         u.Username,
		Role:             string(u.Role),
		AllowedDatabases: u.AllowedDatabases,
		CreatedAt:        u.CreatedAt,
	})
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, "", auth.ActionAdmin); err != nil {
		writeError(w, err)
		return
	}
	username := r.PathValue("username")
	if err := s.authMgr.DeleteUser(username); err != nil {
		writeError(w, err)
		return
	}
	s.auditLog(r, actorName(r), "user.delete", "", "success", username)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted", "username": username})
}

func (s *Server) resolvePrincipalOrDevAdmin(r *http.Request) (auth.Principal, error) {
	if p, ok := principalFromContext(r.Context()); ok {
		return p, nil
	}
	if s.cfg.AuthEnabled {
		return auth.Principal{}, sonaerr.Wrap(sonaerr.CodeUnauthorized, "authentication required", sonaerr.ErrUnauthorized)
	}
	return auth.Principal{Subject: "anonymous", Role: auth.RoleAdmin, AllowedDatabases: []string{"*"}}, nil
}

func (s *Server) handleListAPIKeys(w http.ResponseWriter, r *http.Request) {
	p, err := s.resolvePrincipalOrDevAdmin(r)
	if err != nil {
		writeError(w, err)
		return
	}
	keys := s.authMgr.ListAPIKeys(p)
	writeJSON(w, http.StatusOK, map[string]any{"api_keys": keys})
}

func (s *Server) handleCreateAPIKey(w http.ResponseWriter, r *http.Request) {
	p, err := s.resolvePrincipalOrDevAdmin(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var req protocol.CreateAPIKeyRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, err)
		return
	}
	role, err := auth.ParseRole(req.Role)
	if err != nil {
		writeError(w, err)
		return
	}
	// Non-admins cannot mint keys with admin privileges or databases outside their own scope.
	if p.Role != auth.RoleAdmin {
		if role == auth.RoleAdmin || (p.Role == auth.RoleReadOnly && role != auth.RoleReadOnly) {
			writeError(w, sonaerr.Wrap(sonaerr.CodeForbidden, "cannot create API key with higher privilege than caller", sonaerr.ErrForbidden))
			return
		}
		for _, db := range req.AllowedDatabases {
			if err := auth.Authorize(p, db, auth.ActionRead); err != nil {
				writeError(w, err)
				return
			}
		}
	}

	meta, plaintext, err := s.authMgr.CreateAPIKey(p.Subject, req.Name, role, req.AllowedDatabases)
	if err != nil {
		writeError(w, err)
		return
	}
	s.auditLog(r, p.Subject, "apikey.create", "", "success", meta.ID)
	writeJSON(w, http.StatusCreated, protocol.CreateAPIKeyResponse{
		ID:               meta.ID,
		Name:             meta.Name,
		Prefix:           meta.Prefix,
		Key:              plaintext,
		Owner:            meta.Owner,
		Role:             string(meta.Role),
		AllowedDatabases: meta.AllowedDatabases,
		CreatedAt:        meta.CreatedAt,
	})
}

func (s *Server) handleRevokeAPIKey(w http.ResponseWriter, r *http.Request) {
	p, err := s.resolvePrincipalOrDevAdmin(r)
	if err != nil {
		writeError(w, err)
		return
	}
	id := r.PathValue("id")
	if err := s.authMgr.RevokeAPIKey(id, p); err != nil {
		writeError(w, err)
		return
	}
	s.auditLog(r, p.Subject, "apikey.revoke", "", "success", id)
	writeJSON(w, http.StatusOK, map[string]string{"status": "revoked", "id": id})
}

func (s *Server) handleListDatabases(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, "", auth.ActionRead); err != nil {
		writeError(w, err)
		return
	}
	dbs, err := s.engine.ListDatabases()
	if err != nil {
		writeError(w, err)
		return
	}
	p, hasPrincipal := principalFromContext(r.Context())
	resp := protocol.ListDatabasesResponse{
		Databases: make([]protocol.DatabaseResponse, 0, len(dbs)),
	}
	for _, db := range dbs {
		if hasPrincipal && auth.Authorize(p, db.Name, auth.ActionRead) != nil {
			continue
		}
		resp.Databases = append(resp.Databases, protocol.DatabaseResponse{
			Name:      db.Name,
			Tables:    db.Tables,
			CreatedAt: db.CreatedAt,
		})
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleCreateDatabase(w http.ResponseWriter, r *http.Request) {
	var req protocol.CreateDatabaseRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, err)
		return
	}
	if err := s.authorize(r, "", auth.ActionAdmin); err != nil {
		writeError(w, err)
		return
	}
	if err := s.ensureWritable(); err != nil {
		writeError(w, err)
		return
	}
	if err := s.engine.CreateDatabase(req.Name); err != nil {
		writeError(w, err)
		return
	}
	s.auditLog(r, actorName(r), "db.create", req.Name, "success", "")
	writeJSON(w, http.StatusCreated, protocol.DatabaseResponse{
		Name:   req.Name,
		Tables: 0,
	})
}

func (s *Server) handleDropDatabase(w http.ResponseWriter, r *http.Request) {
	dbName := r.PathValue("db")
	if err := s.authorize(r, dbName, auth.ActionAdmin); err != nil {
		writeError(w, err)
		return
	}
	if err := s.ensureWritable(); err != nil {
		writeError(w, err)
		return
	}
	if err := s.engine.DropDatabase(dbName); err != nil {
		writeError(w, err)
		return
	}
	s.auditLog(r, actorName(r), "db.drop", dbName, "success", "")
	writeJSON(w, http.StatusOK, map[string]string{
		"status":   "deleted",
		"database": dbName,
	})
}

func (s *Server) handleListTables(w http.ResponseWriter, r *http.Request) {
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
	resp := protocol.ListTablesResponse{
		Database: dbName,
		Tables:   make([]protocol.TableResponse, 0, len(tables)),
	}
	for _, tbl := range tables {
		resp.Tables = append(resp.Tables, protocol.TableResponse{
			Database:    tbl.Database,
			Name:        tbl.Name,
			RecordCount: tbl.RecordCount,
		})
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleCreateTable(w http.ResponseWriter, r *http.Request) {
	dbName := r.PathValue("db")
	if err := s.authorize(r, dbName, auth.ActionDDL); err != nil {
		writeError(w, err)
		return
	}
	var req protocol.CreateTableRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, err)
		return
	}
	if err := s.engine.CreateTable(dbName, req.Name); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, protocol.TableResponse{
		Database:    dbName,
		Name:        req.Name,
		RecordCount: 0,
	})
}

func (s *Server) handleDropTable(w http.ResponseWriter, r *http.Request) {
	dbName := r.PathValue("db")
	tableName := r.PathValue("table")
	if err := s.authorize(r, dbName, auth.ActionDDL); err != nil {
		writeError(w, err)
		return
	}
	if err := s.engine.DropTable(dbName, tableName); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"status":   "deleted",
		"database": dbName,
		"table":    tableName,
	})
}

func (s *Server) handleInsertRecord(w http.ResponseWriter, r *http.Request) {
	dbName := r.PathValue("db")
	tableName := r.PathValue("table")
	if err := s.authorize(r, dbName, auth.ActionWrite); err != nil {
		writeError(w, err)
		return
	}
	if err := s.checkOrgStorageQuota(dbName); err != nil {
		writeError(w, err)
		return
	}

	var req protocol.InsertRecordRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, err)
		return
	}
	if len(bytes.TrimSpace(req.Value)) == 0 {
		writeError(w, sonaerr.Wrap(sonaerr.CodeInvalidInput, "record value is required", sonaerr.ErrInvalidInput))
		return
	}

	rec, err := s.engine.Insert(dbName, tableName, req.Key, bytes.TrimSpace(req.Value))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, toRecordResponse(dbName, tableName, rec))
}

func (s *Server) handleGetRecord(w http.ResponseWriter, r *http.Request) {
	dbName := r.PathValue("db")
	tableName := r.PathValue("table")
	key := r.PathValue("key")
	if err := s.authorize(r, dbName, auth.ActionRead); err != nil {
		writeError(w, err)
		return
	}

	rec, err := s.engine.Get(dbName, tableName, key)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toRecordResponse(dbName, tableName, rec))
}

func (s *Server) handleUpdateRecord(w http.ResponseWriter, r *http.Request) {
	dbName := r.PathValue("db")
	tableName := r.PathValue("table")
	key := r.PathValue("key")
	if err := s.authorize(r, dbName, auth.ActionWrite); err != nil {
		writeError(w, err)
		return
	}
	if err := s.checkOrgStorageQuota(dbName); err != nil {
		writeError(w, err)
		return
	}

	var req protocol.UpdateRecordRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, err)
		return
	}
	if len(bytes.TrimSpace(req.Value)) == 0 {
		writeError(w, sonaerr.Wrap(sonaerr.CodeInvalidInput, "record value is required", sonaerr.ErrInvalidInput))
		return
	}

	rec, err := s.engine.Update(dbName, tableName, key, bytes.TrimSpace(req.Value))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toRecordResponse(dbName, tableName, rec))
}

func (s *Server) handleDeleteRecord(w http.ResponseWriter, r *http.Request) {
	dbName := r.PathValue("db")
	tableName := r.PathValue("table")
	key := r.PathValue("key")
	if err := s.authorize(r, dbName, auth.ActionWrite); err != nil {
		writeError(w, err)
		return
	}

	if err := s.engine.Delete(dbName, tableName, key); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"status":   "deleted",
		"database": dbName,
		"table":    tableName,
		"key":      key,
	})
}

func (s *Server) handleScanRecords(w http.ResponseWriter, r *http.Request) {
	dbName := r.PathValue("db")
	tableName := r.PathValue("table")
	if err := s.authorize(r, dbName, auth.ActionRead); err != nil {
		writeError(w, err)
		return
	}

	records, err := s.engine.Scan(dbName, tableName)
	if err != nil {
		writeError(w, err)
		return
	}
	ts, hasSchema := s.engine.GetTableSchema(dbName, tableName)
	filterQ := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	filtered := make([]protocol.RecordResponse, 0, len(records))
	for _, rec := range records {
		item := toRecordResponseWithSchema(dbName, tableName, rec, hasSchema, ts)
		if filterQ != "" {
			if !strings.Contains(strings.ToLower(item.Key), filterQ) && !strings.Contains(strings.ToLower(string(item.Value)), filterQ) {
				continue
			}
		}
		filtered = append(filtered, item)
	}
	totalCount := len(filtered)
	offset := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("offset")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			offset = n
		}
	}
	limit := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	if offset >= len(filtered) {
		filtered = []protocol.RecordResponse{}
	} else {
		filtered = filtered[offset:]
		if limit > 0 && limit < len(filtered) {
			filtered = filtered[:limit]
		}
	}
	writeJSON(w, http.StatusOK, protocol.ListRecordsResponse{
		Database:   dbName,
		Table:      tableName,
		Count:      len(filtered),
		TotalCount: totalCount,
		Records:    filtered,
	})
}

func (s *Server) handleCompactTable(w http.ResponseWriter, r *http.Request) {
	dbName := r.PathValue("db")
	tableName := r.PathValue("table")
	if err := s.authorize(r, dbName, auth.ActionAdmin); err != nil {
		writeError(w, err)
		return
	}
	if err := s.ensureWritable(); err != nil {
		writeError(w, err)
		return
	}
	if err := s.engine.Compact(dbName, tableName); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"status":   "compacted",
		"database": dbName,
		"table":    tableName,
	})
}

func (s *Server) handleSQLQuery(w http.ResponseWriter, r *http.Request) {
	var req protocol.SQLQueryRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, err)
		return
	}
	s.execAndWriteSQL(w, r, req.Database, req.SQL, req.Params, nil)
}

func (s *Server) handleDatabaseSQLQuery(w http.ResponseWriter, r *http.Request) {
	dbName := r.PathValue("db")
	var req protocol.SQLQueryRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, err)
		return
	}
	s.execAndWriteSQL(w, r, dbName, req.SQL, req.Params, nil)
}

func (s *Server) handleBeginTxn(w http.ResponseWriter, r *http.Request) {
	if err := s.ensureWritable(); err != nil {
		writeError(w, err)
		return
	}
	var req protocol.BeginTxnRequest
	if r.ContentLength > 0 {
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, err)
			return
		}
	}
	iso, err := transaction.ParseIsolationLevel(req.IsolationLevel)
	if err != nil {
		writeError(w, err)
		return
	}
	txn, err := s.engine.BeginTxn(iso)
	if err != nil {
		writeError(w, err)
		return
	}
	if p, ok := principalFromContext(r.Context()); ok {
		s.txnMu.Lock()
		s.txnOwners[txn.ID] = p.Subject
		s.txnMu.Unlock()
	}
	writeJSON(w, http.StatusCreated, protocol.TxnResponse{
		TransactionID:  txn.ID,
		IsolationLevel: string(txn.Isolation),
		State:          string(txn.State),
		CreatedAt:      txn.CreatedAt,
	})
}

func (s *Server) handleTxnSQLQuery(w http.ResponseWriter, r *http.Request) {
	txn, err := s.resolveOwnedTxn(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var req protocol.SQLQueryRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, err)
		return
	}
	s.execAndWriteSQL(w, r, req.Database, req.SQL, req.Params, txn)
}

func (s *Server) handleCommitTxn(w http.ResponseWriter, r *http.Request) {
	txn, err := s.resolveOwnedTxn(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.engine.CommitTxn(txn); err != nil {
		writeError(w, err)
		return
	}
	s.clearTxnOwner(txn.ID)
	writeJSON(w, http.StatusOK, protocol.TxnResponse{
		TransactionID:  txn.ID,
		IsolationLevel: string(txn.Isolation),
		State:          string(txn.State),
	})
}

func (s *Server) handleRollbackTxn(w http.ResponseWriter, r *http.Request) {
	txn, err := s.resolveOwnedTxn(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.engine.RollbackTxn(txn); err != nil {
		writeError(w, err)
		return
	}
	s.clearTxnOwner(txn.ID)
	writeJSON(w, http.StatusOK, protocol.TxnResponse{
		TransactionID:  txn.ID,
		IsolationLevel: string(txn.Isolation),
		State:          string(txn.State),
	})
}

func (s *Server) resolveOwnedTxn(r *http.Request) (*transaction.Txn, error) {
	id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
	if err != nil {
		return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, "invalid transaction id", sonaerr.ErrInvalidInput)
	}
	txn, err := s.engine.GetTxn(id)
	if err != nil {
		return nil, err
	}
	if p, ok := principalFromContext(r.Context()); ok && p.Role != auth.RoleAdmin {
		s.txnMu.Lock()
		owner := s.txnOwners[id]
		s.txnMu.Unlock()
		if owner != "" && owner != p.Subject {
			return nil, sonaerr.Wrap(sonaerr.CodeForbidden, "transaction belongs to another user", sonaerr.ErrForbidden)
		}
	}
	return txn, nil
}

func (s *Server) clearTxnOwner(id uint64) {
	s.txnMu.Lock()
	delete(s.txnOwners, id)
	s.txnMu.Unlock()
}

func (s *Server) execAndWriteSQL(w http.ResponseWriter, r *http.Request, dbName, sqlText string, params []any, txn *transaction.Txn) {
	if strings.TrimSpace(sqlText) == "" {
		writeError(w, sonaerr.Wrap(sonaerr.CodeInvalidInput, "sql statement is required", sonaerr.ErrInvalidInput))
		return
	}

	stmt, err := query.Parse(sqlText)
	if err != nil {
		s.recordQueryHistory(actorName(r), dbName, sqlText, "", 0, 0, "error", err.Error())
		writeError(w, err)
		return
	}
	requiredAction, targetDB := classifySQLAction(stmt, dbName)
	if err := s.authorize(r, targetDB, requiredAction); err != nil {
		s.recordQueryHistory(actorName(r), dbName, sqlText, "", 0, 0, "denied", err.Error())
		writeError(w, err)
		return
	}
	if requiredAction == auth.ActionAdmin {
		switch stmt.(type) {
		case query.CreateDatabaseStmt, query.DropDatabaseStmt:
			if err := s.ensureWritable(); err != nil {
				s.recordQueryHistory(actorName(r), dbName, sqlText, "", 0, 0, "denied", err.Error())
				writeError(w, err)
				return
			}
		}
	}
	if requiredAction == auth.ActionWrite || requiredAction == auth.ActionDDL {
		switch stmt.(type) {
		case query.DeleteStmt, query.DropTableStmt, query.DropIndexStmt, query.DropDatabaseStmt:
			// Deletions remain allowed even when an org is at its storage quota.
		default:
			if err := s.checkOrgStorageQuota(targetDB); err != nil {
				s.recordQueryHistory(actorName(r), dbName, sqlText, "", 0, 0, "denied", err.Error())
				writeError(w, err)
				return
			}
		}
	}
	if targetDB != "" {
		s.cloudMgr.RecordQuery(targetDB)
	}

	var res query.Result
	if txn != nil {
		res, err = s.engine.ExecuteSQLInTxn(txn, dbName, sqlText)
	} else if len(params) > 0 {
		res, err = s.engine.ExecuteSQLWithParams(dbName, sqlText, params)
	} else {
		res, err = s.engine.ExecuteSQL(dbName, sqlText)
	}
	if err != nil {
		s.recordQueryHistory(actorName(r), dbName, sqlText, "", 0, 0, "error", err.Error())
		writeError(w, err)
		return
	}
	s.recordQueryHistory(actorName(r), dbName, sqlText, res.Plan, res.RowsAffected, res.DurationMs, "ok", "")

	// Enforce tenant isolation on SHOW DATABASES.
	if _, isShowDB := stmt.(query.ShowDatabasesStmt); isShowDB {
		if p, ok := principalFromContext(r.Context()); ok {
			filtered := make([][]any, 0, len(res.Rows))
			for _, row := range res.Rows {
				if len(row) > 0 {
					if name, ok := row[0].(string); ok && auth.Authorize(p, name, auth.ActionRead) == nil {
						filtered = append(filtered, row)
					}
				}
			}
			res.Rows = filtered
			res.RowsAffected = len(filtered)
		}
	}

	writeJSON(w, http.StatusOK, protocol.SQLQueryResponse{
		Columns:      res.Columns,
		Rows:         res.Rows,
		RowsAffected: res.RowsAffected,
		Plan:         res.Plan,
		Message:      res.Message,
		DurationMs:   res.DurationMs,
	})
}

func classifySQLAction(stmt query.Statement, dbName string) (auth.Action, string) {
	switch s := stmt.(type) {
	case query.CreateDatabaseStmt:
		return auth.ActionAdmin, ""
	case query.DropDatabaseStmt:
		return auth.ActionAdmin, s.Name
	case query.ShowDatabasesStmt:
		return auth.ActionRead, ""
	case query.CreateTableStmt, query.DropTableStmt, query.CreateIndexStmt, query.DropIndexStmt:
		return auth.ActionDDL, dbName
	case query.InsertStmt, query.UpdateStmt, query.DeleteStmt:
		return auth.ActionWrite, dbName
	case query.ExplainStmt:
		return classifySQLAction(s.Inner, dbName)
	default:
		return auth.ActionRead, dbName
	}
}

func (s *Server) handleGetTableSchema(w http.ResponseWriter, r *http.Request) {
	dbName := r.PathValue("db")
	tableName := r.PathValue("table")
	if err := s.authorize(r, dbName, auth.ActionRead); err != nil {
		writeError(w, err)
		return
	}
	ts, ok := s.engine.GetTableSchema(dbName, tableName)
	if !ok {
		tbls, listErr := s.engine.ListTables(dbName)
		if listErr != nil {
			writeError(w, listErr)
			return
		}
		foundKV := false
		for _, t := range tbls {
			if t.Name == tableName {
				foundKV = true
				break
			}
		}
		if !foundKV {
			writeError(w, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("table %s.%s not found", dbName, tableName), sonaerr.ErrTableNotFound))
			return
		}
		writeJSON(w, http.StatusOK, protocol.TableSchemaResponse{
			Database: dbName,
			Table:    tableName,
			Kind:     "kv",
			Columns:  []protocol.ColumnSchemaDTO{},
		})
		return
	}
	cols := make([]protocol.ColumnSchemaDTO, len(ts.Columns))
	for i, c := range ts.Columns {
		cols[i] = protocol.ColumnSchemaDTO{
			Name:       c.Name,
			Type:       string(c.Type),
			PrimaryKey: c.PrimaryKey,
			NotNull:    c.NotNull,
			Unique:     c.Unique,
			RefTable:   c.RefTable,
			RefColumn:  c.RefColumn,
		}
	}
	fks := make([]protocol.ForeignKeyDTO, len(ts.ForeignKeys))
	for i, fk := range ts.ForeignKeys {
		fks[i] = protocol.ForeignKeyDTO{
			Column:    fk.Column,
			RefTable:  fk.RefTable,
			RefColumn: fk.RefColumn,
		}
	}
	writeJSON(w, http.StatusOK, protocol.TableSchemaResponse{
		Database:    ts.Database,
		Table:       ts.Table,
		Kind:        "sql",
		PrimaryKey:  ts.PrimaryKey,
		Columns:     cols,
		ForeignKeys: fks,
	})
}

func (s *Server) handleListIndexes(w http.ResponseWriter, r *http.Request) {
	dbName := r.PathValue("db")
	tableName := r.PathValue("table")
	if err := s.authorize(r, dbName, auth.ActionRead); err != nil {
		writeError(w, err)
		return
	}
	defs, err := s.engine.ListIndexes(dbName, tableName)
	if err != nil {
		writeError(w, err)
		return
	}
	out := make([]protocol.IndexResponse, len(defs))
	for i, d := range defs {
		out[i] = protocol.IndexResponse{
			Name:    d.Name,
			Table:   d.Table,
			Column:  d.Column,
			Unique:  d.Unique,
			Primary: d.Primary,
		}
	}
	writeJSON(w, http.StatusOK, protocol.ListIndexesResponse{
		Database: dbName,
		Table:    tableName,
		Indexes:  out,
	})
}

func (s *Server) handleCreateIndex(w http.ResponseWriter, r *http.Request) {
	dbName := r.PathValue("db")
	tableName := r.PathValue("table")
	if err := s.authorize(r, dbName, auth.ActionDDL); err != nil {
		writeError(w, err)
		return
	}
	var req protocol.CreateIndexRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, err)
		return
	}
	def := schema.IndexDef{
		Name:   req.Name,
		Table:  tableName,
		Column: req.Column,
		Unique: req.Unique,
	}
	if err := s.engine.CreateIndex(dbName, def); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, protocol.IndexResponse{
		Name:   def.Name,
		Table:  def.Table,
		Column: def.Column,
		Unique: def.Unique,
	})
}

func (s *Server) handleDropIndex(w http.ResponseWriter, r *http.Request) {
	dbName := r.PathValue("db")
	tableName := r.PathValue("table")
	indexName := r.PathValue("index")
	if err := s.authorize(r, dbName, auth.ActionDDL); err != nil {
		writeError(w, err)
		return
	}
	if err := s.engine.DropIndex(dbName, tableName, indexName); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"status":   "deleted",
		"database": dbName,
		"table":    tableName,
		"index":    indexName,
	})
}

func (s *Server) handleCheckpoint(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, "", auth.ActionAdmin); err != nil {
		writeError(w, err)
		return
	}
	lsn, err := s.engine.Checkpoint()
	if err != nil {
		writeError(w, err)
		return
	}
	s.auditLog(r, actorName(r), "admin.checkpoint", "", "success", fmt.Sprintf("lsn=%d", lsn))
	writeJSON(w, http.StatusOK, protocol.CheckpointResponse{
		Status:  "ok",
		LastLSN: lsn,
	})
}

func (s *Server) handleIntegrity(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, "", auth.ActionAdmin); err != nil {
		writeError(w, err)
		return
	}
	report, err := s.engine.VerifyIntegrity()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, protocol.IntegrityResponse{
		Valid:          report.Valid,
		FilesChecked:   report.FilesChecked,
		RecordsChecked: report.RecordsChecked,
		Errors:         report.Errors,
	})
}

func (s *Server) authorize(r *http.Request, database string, action auth.Action) error {
	if action == auth.ActionWrite || action == auth.ActionDDL {
		if err := s.ensureWritable(); err != nil {
			return err
		}
	}
	p, ok := principalFromContext(r.Context())
	if !ok {
		if s.cfg.AuthEnabled {
			return sonaerr.Wrap(sonaerr.CodeUnauthorized, "authentication required", sonaerr.ErrUnauthorized)
		}
		return nil
	}
	if err := auth.Authorize(p, database, action); err != nil {
		s.auditLog(r, p.Subject, "rbac.authorize", database, "denied", string(action))
		return err
	}
	return nil
}

func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if !strings.HasPrefix(path, "/api/") || path == "/api/v1/auth/status" || path == "/api/v1/auth/bootstrap" || path == "/api/v1/auth/login" || path == "/api/v1/cloud/plans" || path == "/api/v1/cloud/register" {
			next.ServeHTTP(w, r)
			return
		}

		apiKey := strings.TrimSpace(r.Header.Get("X-API-Key"))
		authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
		if authHdr == "" && path == "/api/v1/stream" {
			if qTok := strings.TrimSpace(r.URL.Query().Get("token")); qTok != "" {
				authHdr = "Bearer " + qTok
			}
		}

		if apiKey == "" && authHdr == "" {
			if s.cfg.AuthEnabled {
				s.auditLog(r, "anonymous", "auth.check", "", "denied", "missing credentials")
				writeError(w, sonaerr.Wrap(sonaerr.CodeUnauthorized, "authentication credentials required", sonaerr.ErrUnauthorized))
				return
			}
			next.ServeHTTP(w, r)
			return
		}

		var principal auth.Principal
		var err error
		if apiKey != "" {
			principal, err = s.authMgr.AuthenticateAPIKey(apiKey)
			if err == nil && s.cfg.AuthEnabled && principal.Subject == "anonymous" {
				err = sonaerr.Wrap(sonaerr.CodeUnauthorized, "anonymous dev API key is invalid when auth is enabled", sonaerr.ErrUnauthorized)
			}
		} else if strings.HasPrefix(strings.ToLower(authHdr), "bearer ") {
			token := strings.TrimSpace(authHdr[7:])
			principal, err = s.authMgr.AuthenticateToken(token)
		} else {
			err = sonaerr.Wrap(sonaerr.CodeUnauthorized, "unsupported Authorization scheme", sonaerr.ErrUnauthorized)
		}

		if err != nil {
			s.auditLog(r, "anonymous", "auth.check", "", "denied", err.Error())
			writeError(w, err)
			return
		}

		ctx := context.WithValue(r.Context(), principalCtxKey, principal)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) rateLimitMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			ip = r.RemoteAddr
		}
		if !s.rateLimiter.Allow(ip) {
			writeError(w, sonaerr.Wrap(sonaerr.CodeRateLimited, "rate limit exceeded", sonaerr.ErrRateLimited))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func principalFromContext(ctx context.Context) (auth.Principal, bool) {
	p, ok := ctx.Value(principalCtxKey).(auth.Principal)
	return p, ok
}

func actorName(r *http.Request) string {
	if p, ok := principalFromContext(r.Context()); ok {
		return p.Subject
	}
	return "anonymous"
}

func (s *Server) auditLog(r *http.Request, actor, action, database, outcome, detail string) {
	if s.audit == nil {
		return
	}
	s.audit.Log(security.AuditEvent{
		Actor:    actor,
		Action:   action,
		Resource: r.URL.Path,
		Database: database,
		Outcome:  outcome,
		RemoteIP: r.RemoteAddr,
		Detail:   detail,
	})
}

func toRecordResponseWithSchema(dbName, tableName string, rec storage.Record, hasSchema bool, ts schema.TableSchema) protocol.RecordResponse {
	val := rec.Value
	if hasSchema {
		if row, err := schema.DecodeRow(ts, val); err == nil {
			plain := make(map[string]any, len(row))
			for k, v := range row {
				plain[k] = v.ToAny()
			}
			if enc, mErr := json.Marshal(plain); mErr == nil {
				val = enc
			}
		}
	}
	if !json.Valid(val) {
		encoded, _ := json.Marshal(string(val))
		val = encoded
	}
	return protocol.RecordResponse{
		Database:  dbName,
		Table:     tableName,
		Key:       rec.Key,
		Value:     json.RawMessage(val),
		LSN:       rec.LSN,
		UpdatedAt: rec.UpdatedAt,
	}
}

func toRecordResponse(dbName, tableName string, rec storage.Record) protocol.RecordResponse {
	return toRecordResponseWithSchema(dbName, tableName, rec, false, schema.TableSchema{})
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("invalid JSON request body: %v", err), sonaerr.ErrInvalidInput)
	}
	if dec.More() {
		return sonaerr.Wrap(sonaerr.CodeInvalidInput, "request body must contain a single JSON object", sonaerr.ErrInvalidInput)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, err error) {
	code := sonaerr.CodeOf(err)
	status := http.StatusInternalServerError
	switch code {
	case sonaerr.CodeInvalidInput:
		status = http.StatusBadRequest
	case sonaerr.CodeUnauthorized:
		status = http.StatusUnauthorized
	case sonaerr.CodeForbidden, sonaerr.CodeQuotaExceeded, sonaerr.CodeReadOnly:
		status = http.StatusForbidden
	case sonaerr.CodeNotFound:
		status = http.StatusNotFound
	case sonaerr.CodeAlreadyExists, sonaerr.CodeDeadlock, sonaerr.CodeTxnClosed:
		status = http.StatusConflict
	case sonaerr.CodeRateLimited:
		status = http.StatusTooManyRequests
	}

	msg := err.Error()
	prefix := string(code) + ": "
	msg = strings.TrimPrefix(msg, prefix)

	writeJSON(w, status, protocol.ErrorResponse{
		Error: protocol.ErrorDetail{
			Code:    string(code),
			Message: msg,
		},
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (sr *statusRecorder) Unwrap() http.ResponseWriter {
	return sr.ResponseWriter
}

func (s *Server) loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		dur := time.Since(start)
		s.reqCount.Add(1)
		s.totalLatencyUs.Add(uint64(dur.Microseconds()))
		if rec.status >= 400 {
			s.errCount.Add(1)
		}
		s.logger.Info("http request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"duration_ms", dur.Milliseconds(),
		)
	})
}

func (s *Server) recoverMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.logger.Error("panic recovered", "panic", rec, "stack", string(debug.Stack()))
				writeError(w, sonaerr.New(sonaerr.CodeInternal, "internal server error"))
			}
		}()
		next.ServeHTTP(w, r)
	})
}
