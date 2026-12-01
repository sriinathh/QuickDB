package wire

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/sonadb/sona-db/internal/auth"
	"github.com/sonadb/sona-db/internal/engine"
	"github.com/sonadb/sona-db/internal/query"
	"github.com/sonadb/sona-db/internal/replication"
	sonaerr "github.com/sonadb/sona-db/pkg/errors"
	"github.com/sonadb/sona-db/pkg/protocol"
)

const (
	// Magic identifies SONA Wire Protocol v1 frames.
	Magic           = "SWP1"
	HeaderSize      = 10
	MaxPayloadBytes = 16 << 20
)

// FrameType identifies whether a wire frame is a request, success response, or error response.
type FrameType uint8

const (
	FrameRequest  FrameType = 0x01
	FrameResponse FrameType = 0x02
	FrameError    FrameType = 0x03
)

// OpCode identifies the RPC command carried inside a wire frame.
type OpCode uint8

const (
	OpPing         OpCode = 0x01
	OpAuth         OpCode = 0x02
	OpUseDB        OpCode = 0x03
	OpQuery        OpCode = 0x04
	OpPrepare      OpCode = 0x05
	OpExecPrepared OpCode = 0x06
	OpKVGet        OpCode = 0x07
	OpKVPut        OpCode = 0x08
	OpKVDelete     OpCode = 0x09
	OpHealth       OpCode = 0x0A
)

// Frame is a single length-prefixed SONA Wire Protocol v1 packet.
type Frame struct {
	Type    FrameType
	Op      OpCode
	Payload []byte
}

// WriteFrame writes a complete SWP1 frame atomically to w.
func WriteFrame(w io.Writer, frameType FrameType, op OpCode, payload []byte) error {
	if len(payload) > MaxPayloadBytes {
		return fmt.Errorf("wire: payload size %d exceeds max %d", len(payload), MaxPayloadBytes)
	}
	var hdr [HeaderSize]byte
	copy(hdr[0:4], Magic)
	hdr[4] = byte(frameType)
	hdr[5] = byte(op)
	binary.BigEndian.PutUint32(hdr[6:10], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := w.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

// ReadFrame reads and validates the next SWP1 frame from r.
func ReadFrame(r io.Reader) (Frame, error) {
	var hdr [HeaderSize]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return Frame{}, err
	}
	if string(hdr[0:4]) != Magic {
		return Frame{}, fmt.Errorf("wire: invalid magic %q", string(hdr[0:4]))
	}
	length := binary.BigEndian.Uint32(hdr[6:10])
	if length > MaxPayloadBytes {
		return Frame{}, fmt.Errorf("wire: payload size %d exceeds max %d", length, MaxPayloadBytes)
	}
	payload := make([]byte, length)
	if length > 0 {
		if _, err := io.ReadFull(r, payload); err != nil {
			return Frame{}, err
		}
	}
	return Frame{
		Type:    FrameType(hdr[4]),
		Op:      OpCode(hdr[5]),
		Payload: payload,
	}, nil
}

// Server serves SONA DB requests over the native SWP1 binary TCP protocol.
type Server struct {
	eng          *engine.Engine
	authMgr      *auth.Manager
	repMgr       *replication.Manager
	authRequired bool
	logger       *slog.Logger

	mu       sync.Mutex
	listener net.Listener
	closed   bool
	wg       sync.WaitGroup
}

// NewServer constructs a native wire protocol server backed by eng, authMgr, and repMgr.
func NewServer(eng *engine.Engine, authMgr *auth.Manager, repMgr *replication.Manager, authRequired bool, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	return &Server{
		eng:          eng,
		authMgr:      authMgr,
		repMgr:       repMgr,
		authRequired: authRequired,
		logger:       logger,
	}
}

// Start binds addr and spawns the accept loop.
func (s *Server) Start(addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, fmt.Sprintf("failed to listen wire protocol on %s", addr), err)
	}
	s.mu.Lock()
	s.listener = ln
	s.closed = false
	s.mu.Unlock()

	s.logger.Info("sona-wire listening", "address", ln.Addr().String())
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				s.mu.Lock()
				closed := s.closed
				s.mu.Unlock()
				if closed || errors.Is(err, net.ErrClosed) {
					return
				}
				continue
			}
			s.wg.Add(1)
			go func(c net.Conn) {
				defer s.wg.Done()
				s.ServeConn(context.Background(), c)
			}(conn)
		}
	}()
	return nil
}

// Addr returns the bound listener address, if listening.
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener != nil {
		return s.listener.Addr().String()
	}
	return ""
}

// Shutdown stops accepting new wire connections and waits for active handlers up to ctx deadline.
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	s.closed = true
	ln := s.listener
	s.mu.Unlock()

	if ln != nil {
		_ = ln.Close()
	}
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type wireSession struct {
	principal *auth.Principal
	database  string
}

type authRequest struct {
	APIKey   string `json:"api_key,omitempty"`
	Token    string `json:"token,omitempty"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
}

type useDBRequest struct {
	Database string `json:"database"`
}

type kvRequest struct {
	Database string          `json:"database,omitempty"`
	Table    string          `json:"table"`
	Key      string          `json:"key"`
	Value    json.RawMessage `json:"value,omitempty"`
}

type execPreparedReq struct {
	ID     string `json:"id"`
	Params []any  `json:"params,omitempty"`
}

// ServeConn handles SWP1 request frames on conn until EOF or context cancellation.
func (s *Server) ServeConn(ctx context.Context, conn net.Conn) {
	defer func() { _ = conn.Close() }()
	sess := &wireSession{}

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		frame, err := ReadFrame(conn)
		if err != nil {
			return
		}
		if frame.Type != FrameRequest {
			_ = writeWireError(conn, frame.Op, sonaerr.Wrap(sonaerr.CodeInvalidInput, "expected request frame", sonaerr.ErrInvalidInput))
			continue
		}

		respPayload, opErr := s.dispatch(sess, frame)
		if opErr != nil {
			if err := writeWireError(conn, frame.Op, opErr); err != nil {
				return
			}
			continue
		}
		if err := WriteFrame(conn, FrameResponse, frame.Op, respPayload); err != nil {
			return
		}
	}
}

func (s *Server) dispatch(sess *wireSession, frame Frame) ([]byte, error) {
	switch frame.Op {
	case OpPing:
		return json.Marshal(map[string]any{"pong": true, "protocol": Magic})

	case OpHealth:
		st, err := s.eng.Stats()
		if err != nil {
			return nil, err
		}
		return json.Marshal(protocol.HealthResponse{
			Status:       "ok",
			Engine:       "sona-core",
			Version:      st.Version,
			UptimeSec:    st.Uptime.Seconds(),
			Databases:    st.Databases,
			TotalTables:  st.TotalTables,
			TotalRecords: st.TotalRecords,
			LastLSN:      st.LastLSN,
		})

	case OpAuth:
		if s.authMgr == nil {
			return json.Marshal(map[string]any{"authenticated": true})
		}
		var req authRequest
		if err := json.Unmarshal(frame.Payload, &req); err != nil {
			return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, "invalid auth payload", sonaerr.ErrInvalidInput)
		}
		var principal auth.Principal
		var err error
		switch {
		case req.APIKey != "":
			principal, err = s.authMgr.AuthenticateAPIKey(req.APIKey)
		case req.Token != "":
			principal, err = s.authMgr.AuthenticateToken(req.Token)
		case req.Username != "":
			principal, _, err = s.authMgr.AuthenticatePassword(req.Username, req.Password)
		default:
			err = sonaerr.Wrap(sonaerr.CodeUnauthorized, "credentials required", sonaerr.ErrUnauthorized)
		}
		if err != nil {
			return nil, err
		}
		sess.principal = &principal
		return json.Marshal(map[string]any{
			"authenticated":     true,
			"username":          principal.Subject,
			"role":              principal.Role,
			"allowed_databases": principal.AllowedDatabases,
		})

	case OpUseDB:
		var req useDBRequest
		if err := json.Unmarshal(frame.Payload, &req); err != nil {
			return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, "invalid use_db payload", sonaerr.ErrInvalidInput)
		}
		sess.database = strings.TrimSpace(req.Database)
		return json.Marshal(map[string]string{"database": sess.database})

	case OpQuery:
		var req protocol.SQLQueryRequest
		if err := json.Unmarshal(frame.Payload, &req); err != nil {
			return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, "invalid query payload", sonaerr.ErrInvalidInput)
		}
		dbName := firstNonEmpty(req.Database, sess.database)
		stmt, err := query.Parse(req.SQL)
		if err != nil {
			return nil, err
		}
		action, targetDB := classifyStatement(stmt, dbName)
		if err := s.authorize(sess, targetDB, action, stmt); err != nil {
			return nil, err
		}
		res, err := s.eng.ExecuteSQLWithParams(dbName, req.SQL, req.Params)
		if err != nil {
			return nil, err
		}
		return json.Marshal(res)

	case OpPrepare:
		var req protocol.PrepareSQLRequest
		if err := json.Unmarshal(frame.Payload, &req); err != nil {
			return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, "invalid prepare payload", sonaerr.ErrInvalidInput)
		}
		dbName := firstNonEmpty(req.Database, sess.database)
		stmt, err := query.Parse(req.SQL)
		if err != nil {
			return nil, err
		}
		action, targetDB := classifyStatement(stmt, dbName)
		if err := s.authorize(sess, targetDB, action, stmt); err != nil {
			return nil, err
		}
		ps, err := s.eng.PrepareSQL(dbName, req.SQL)
		if err != nil {
			return nil, err
		}
		return json.Marshal(protocol.PrepareSQLResponse{
			ID:       ps.ID,
			Database: ps.Database,
			SQL:      ps.SQL,
		})

	case OpExecPrepared:
		var req execPreparedReq
		if err := json.Unmarshal(frame.Payload, &req); err != nil {
			return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, "invalid execute_prepared payload", sonaerr.ErrInvalidInput)
		}
		ps, ok := s.eng.GetPrepared(req.ID)
		if !ok {
			return nil, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("prepared statement %q not found", req.ID), sonaerr.ErrNotFound)
		}
		action, targetDB := classifyStatement(ps.Stmt, ps.Database)
		if err := s.authorize(sess, targetDB, action, ps.Stmt); err != nil {
			return nil, err
		}
		res, err := s.eng.ExecutePrepared(req.ID, req.Params)
		if err != nil {
			return nil, err
		}
		return json.Marshal(res)

	case OpKVGet:
		var req kvRequest
		if err := json.Unmarshal(frame.Payload, &req); err != nil {
			return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, "invalid kv_get payload", sonaerr.ErrInvalidInput)
		}
		dbName := firstNonEmpty(req.Database, sess.database)
		if err := s.authorize(sess, dbName, auth.ActionRead, nil); err != nil {
			return nil, err
		}
		rec, err := s.eng.Get(dbName, req.Table, req.Key)
		if err != nil {
			return nil, err
		}
		return json.Marshal(protocol.RecordResponse{
			Database:  dbName,
			Table:     req.Table,
			Key:       rec.Key,
			Value:     json.RawMessage(rec.Value),
			LSN:       rec.LSN,
			UpdatedAt: rec.UpdatedAt,
		})

	case OpKVPut:
		var req kvRequest
		if err := json.Unmarshal(frame.Payload, &req); err != nil {
			return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, "invalid kv_put payload", sonaerr.ErrInvalidInput)
		}
		dbName := firstNonEmpty(req.Database, sess.database)
		if err := s.authorize(sess, dbName, auth.ActionWrite, nil); err != nil {
			return nil, err
		}
		rec, err := s.eng.Put(dbName, req.Table, req.Key, req.Value)
		if err != nil {
			return nil, err
		}
		return json.Marshal(protocol.RecordResponse{
			Database:  dbName,
			Table:     req.Table,
			Key:       rec.Key,
			Value:     json.RawMessage(rec.Value),
			LSN:       rec.LSN,
			UpdatedAt: rec.UpdatedAt,
		})

	case OpKVDelete:
		var req kvRequest
		if err := json.Unmarshal(frame.Payload, &req); err != nil {
			return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, "invalid kv_delete payload", sonaerr.ErrInvalidInput)
		}
		dbName := firstNonEmpty(req.Database, sess.database)
		if err := s.authorize(sess, dbName, auth.ActionWrite, nil); err != nil {
			return nil, err
		}
		if err := s.eng.Delete(dbName, req.Table, req.Key); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]string{"status": "deleted", "key": req.Key})

	default:
		return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("unsupported wire opcode 0x%02x", uint8(frame.Op)), sonaerr.ErrInvalidInput)
	}
}

func (s *Server) authorize(sess *wireSession, db string, action auth.Action, stmt query.Statement) error {
	if s.repMgr != nil && s.repMgr.IsReadOnly() {
		if action == auth.ActionWrite || action == auth.ActionDDL {
			return sonaerr.Wrap(sonaerr.CodeReadOnly, "node is running as a read-only replica", sonaerr.ErrReadOnlyReplica)
		}
		switch stmt.(type) {
		case query.CreateDatabaseStmt, query.DropDatabaseStmt:
			return sonaerr.Wrap(sonaerr.CodeReadOnly, "node is running as a read-only replica", sonaerr.ErrReadOnlyReplica)
		}
	}
	if sess.principal == nil {
		if s.authRequired {
			return sonaerr.Wrap(sonaerr.CodeUnauthorized, "authentication required", sonaerr.ErrUnauthorized)
		}
		return nil
	}
	return auth.Authorize(*sess.principal, db, action)
}

func classifyStatement(stmt query.Statement, dbName string) (auth.Action, string) {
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
		return classifyStatement(s.Inner, dbName)
	default:
		return auth.ActionRead, dbName
	}
}

func writeWireError(w io.Writer, op OpCode, err error) error {
	code := sonaerr.CodeOf(err)
	msg := strings.TrimPrefix(err.Error(), string(code)+": ")
	payload, _ := json.Marshal(protocol.ErrorResponse{
		Error: protocol.ErrorDetail{
			Code:    string(code),
			Message: msg,
		},
	})
	return WriteFrame(w, FrameError, op, payload)
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	return strings.TrimSpace(b)
}

// Client speaks the native SWP1 binary wire protocol over an established net.Conn.
type Client struct {
	mu   sync.Mutex
	conn net.Conn
}

// Dial connects to a SONA DB wire protocol endpoint with timeout.
func Dial(addr string, timeout time.Duration) (*Client, error) {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return nil, err
	}
	return &Client{conn: conn}, nil
}

// NewClient wraps an existing net.Conn (including in-memory net.Pipe connections).
func NewClient(conn net.Conn) *Client {
	return &Client{conn: conn}
}

// Close closes the underlying connection.
func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		return nil
	}
	err := c.conn.Close()
	c.conn = nil
	return err
}

func (c *Client) call(op OpCode, reqBody any, dst any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		return sonaerr.Wrap(sonaerr.CodeEngineClosed, "wire connection is closed", sonaerr.ErrEngineClosed)
	}

	var payload []byte
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		payload = b
	}
	if err := WriteFrame(c.conn, FrameRequest, op, payload); err != nil {
		return err
	}
	resp, err := ReadFrame(c.conn)
	if err != nil {
		return err
	}
	if resp.Type == FrameError {
		var errEnv protocol.ErrorResponse
		if jsonErr := json.Unmarshal(resp.Payload, &errEnv); jsonErr == nil && errEnv.Error.Message != "" {
			return sonaerr.Wrap(sonaerr.Code(errEnv.Error.Code), errEnv.Error.Message, errors.New(errEnv.Error.Message))
		}
		return errors.New(string(resp.Payload))
	}
	if dst != nil && len(resp.Payload) > 0 {
		return json.Unmarshal(resp.Payload, dst)
	}
	return nil
}

func (c *Client) Ping() error {
	return c.call(OpPing, nil, nil)
}

func (c *Client) Health() (protocol.HealthResponse, error) {
	var out protocol.HealthResponse
	err := c.call(OpHealth, nil, &out)
	return out, err
}

func (c *Client) AuthWithPassword(username, password string) error {
	return c.call(OpAuth, authRequest{Username: username, Password: password}, nil)
}

func (c *Client) AuthWithAPIKey(apiKey string) error {
	return c.call(OpAuth, authRequest{APIKey: apiKey}, nil)
}

func (c *Client) UseDatabase(db string) error {
	return c.call(OpUseDB, useDBRequest{Database: db}, nil)
}

func (c *Client) Query(sqlText string, params ...any) (query.Result, error) {
	var out query.Result
	err := c.call(OpQuery, protocol.SQLQueryRequest{SQL: sqlText, Params: params}, &out)
	return out, err
}

func (c *Client) Prepare(sqlText string) (protocol.PrepareSQLResponse, error) {
	var out protocol.PrepareSQLResponse
	err := c.call(OpPrepare, protocol.PrepareSQLRequest{SQL: sqlText}, &out)
	return out, err
}

func (c *Client) ExecutePrepared(id string, params ...any) (query.Result, error) {
	var out query.Result
	err := c.call(OpExecPrepared, execPreparedReq{ID: id, Params: params}, &out)
	return out, err
}

func (c *Client) KVPut(table, key string, value any) (protocol.RecordResponse, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return protocol.RecordResponse{}, err
	}
	var out protocol.RecordResponse
	err = c.call(OpKVPut, kvRequest{Table: table, Key: key, Value: raw}, &out)
	return out, err
}

func (c *Client) KVGet(table, key string) (protocol.RecordResponse, error) {
	var out protocol.RecordResponse
	err := c.call(OpKVGet, kvRequest{Table: table, Key: key}, &out)
	return out, err
}

func (c *Client) KVDelete(table, key string) error {
	return c.call(OpKVDelete, kvRequest{Table: table, Key: key}, nil)
}
