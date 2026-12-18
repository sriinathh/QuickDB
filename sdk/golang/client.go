package quickdb

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const DefaultBaseURL = "http://127.0.0.1:7070"
const DefaultTimeout = 10 * time.Second

// Config configures a QuickDB Go SDK client.
type Config struct {
	BaseURL    string
	Database   string
	APIKey     string
	Token      string
	Timeout    time.Duration
	HTTPClient *http.Client
}

// APIError represents a structured error returned by the QuickDB server.
type APIError struct {
	StatusCode int
	Code       string
	Message    string
}

func (e *APIError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("quickdb (%d %s): %s", e.StatusCode, e.Code, e.Message)
	}
	return fmt.Sprintf("quickdb (%d): %s", e.StatusCode, e.Message)
}

// Record represents a stored key-value record.
type Record struct {
	Database  string          `json:"database"`
	Table     string          `json:"table"`
	Key       string          `json:"key"`
	Value     json.RawMessage `json:"value"`
	LSN       uint64          `json:"lsn"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// QueryResult represents the result of a SQL query execution.
type QueryResult struct {
	Columns      []string `json:"columns,omitempty"`
	Rows         [][]any  `json:"rows,omitempty"`
	RowsAffected int      `json:"rows_affected"`
	Plan         string   `json:"plan,omitempty"`
	Message      string   `json:"message,omitempty"`
	DurationMs   float64  `json:"duration_ms"`
}

// PreparedStatement describes a prepared SQL statement handle stored on the server.
type PreparedStatement struct {
	ID       string `json:"id"`
	Database string `json:"database,omitempty"`
	SQL      string `json:"sql"`
}

// ReplicationStatus reports node replication role and LSN synchronization progress.
type ReplicationStatus struct {
	Role              string            `json:"role"`
	PrimaryURL        string            `json:"primary_url,omitempty"`
	AppliedLSN        uint64            `json:"applied_lsn"`
	LocalLastLSN      uint64            `json:"local_last_lsn"`
	LastSyncAt        *time.Time        `json:"last_sync_at,omitempty"`
	LastError         string            `json:"last_error,omitempty"`
	ReplicaHeartbeats map[string]string `json:"replica_heartbeats,omitempty"`
}

// HealthStatus represents server and engine health diagnostics.
type HealthStatus struct {
	Status       string  `json:"status"`
	Engine       string  `json:"engine"`
	Version      string  `json:"version"`
	UptimeSec    float64 `json:"uptime_seconds"`
	Databases    int     `json:"databases"`
	TotalTables  int     `json:"total_tables"`
	TotalRecords int     `json:"total_records"`
	LastLSN      uint64  `json:"last_lsn"`
}

// DatabaseInfo describes a database.
type DatabaseInfo struct {
	Name      string    `json:"name"`
	Tables    int       `json:"tables"`
	CreatedAt time.Time `json:"created_at,omitempty"`
}

// TableInfo describes a table.
type TableInfo struct {
	Database    string `json:"database"`
	Name        string `json:"name"`
	RecordCount int    `json:"record_count"`
}

// LoginResult holds the bearer token and identity returned by Login.
type LoginResult struct {
	Token            string   `json:"token"`
	TokenType        string   `json:"token_type"`
	Username         string   `json:"username"`
	Role             string   `json:"role"`
	AllowedDatabases []string `json:"allowed_databases"`
}

// Transaction represents an active ACID transaction on the QuickDB server.
type Transaction struct {
	client         *Client
	ID             uint64 `json:"transaction_id"`
	IsolationLevel string `json:"isolation_level"`
	State          string `json:"state"`
}

// Client communicates with a QuickDB server over its HTTP/JSON v1 API.
type Client struct {
	mu         sync.RWMutex
	baseURL    string
	database   string
	apiKey     string
	token      string
	httpClient *http.Client
}

// NewClient constructs a configured QuickDB Client.
func NewClient(cfg Config) *Client {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = DefaultBaseURL
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: timeout}
	}
	return &Client{
		baseURL:    base,
		database:   strings.TrimSpace(cfg.Database),
		apiKey:     strings.TrimSpace(cfg.APIKey),
		token:      strings.TrimSpace(cfg.Token),
		httpClient: hc,
	}
}

// UseDatabase selects the default database for subsequent operations.
func (c *Client) UseDatabase(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.database = strings.TrimSpace(name)
}

// SetAPIKey configures an X-API-Key credential.
func (c *Client) SetAPIKey(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.apiKey = strings.TrimSpace(key)
}

// SetToken configures a Bearer token credential.
func (c *Client) SetToken(token string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.token = strings.TrimSpace(token)
}

// Login authenticates with username and password and stores the returned Bearer token.
func (c *Client) Login(ctx context.Context, username, password string) (LoginResult, error) {
	var out LoginResult
	err := c.do(ctx, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": username,
		"password": password,
	}, &out)
	if err != nil {
		return LoginResult{}, err
	}
	c.SetToken(out.Token)
	return out, nil
}

// Health returns server and core engine health metrics.
func (c *Client) Health(ctx context.Context) (HealthStatus, error) {
	var out HealthStatus
	err := c.do(ctx, http.MethodGet, "/healthz", nil, &out)
	return out, err
}

// CreateDatabase creates a new database.
func (c *Client) CreateDatabase(ctx context.Context, name string) (DatabaseInfo, error) {
	var out DatabaseInfo
	err := c.do(ctx, http.MethodPost, "/api/v1/databases", map[string]string{"name": name}, &out)
	return out, err
}

// DropDatabase drops an existing database.
func (c *Client) DropDatabase(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodDelete, "/api/v1/databases/"+url.PathEscape(name), nil, nil)
}

// ListDatabases lists databases visible to the authenticated principal.
func (c *Client) ListDatabases(ctx context.Context) ([]DatabaseInfo, error) {
	var out struct {
		Databases []DatabaseInfo `json:"databases"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v1/databases", nil, &out); err != nil {
		return nil, err
	}
	return out.Databases, nil
}

// CreateTable creates a schema-less table in the currently selected database.
func (c *Client) CreateTable(ctx context.Context, table string) (TableInfo, error) {
	db, err := c.requireDatabase()
	if err != nil {
		return TableInfo{}, err
	}
	var out TableInfo
	err = c.do(ctx, http.MethodPost, fmt.Sprintf("/api/v1/databases/%s/tables", url.PathEscape(db)), map[string]string{"name": table}, &out)
	return out, err
}

// DropTable deletes a table from the currently selected database.
func (c *Client) DropTable(ctx context.Context, table string) error {
	db, err := c.requireDatabase()
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodDelete, fmt.Sprintf("/api/v1/databases/%s/tables/%s", url.PathEscape(db), url.PathEscape(table)), nil, nil)
}

// ListTables lists tables in the currently selected database.
func (c *Client) ListTables(ctx context.Context) ([]TableInfo, error) {
	db, err := c.requireDatabase()
	if err != nil {
		return nil, err
	}
	var out struct {
		Tables []TableInfo `json:"tables"`
	}
	if err := c.do(ctx, http.MethodGet, fmt.Sprintf("/api/v1/databases/%s/tables", url.PathEscape(db)), nil, &out); err != nil {
		return nil, err
	}
	return out.Tables, nil
}

// Insert creates a new key-value record in table.
func (c *Client) Insert(ctx context.Context, table, key string, value any) (Record, error) {
	db, err := c.requireDatabase()
	if err != nil {
		return Record{}, err
	}
	raw, err := marshalValue(value)
	if err != nil {
		return Record{}, err
	}
	var out Record
	path := fmt.Sprintf("/api/v1/databases/%s/tables/%s/records", url.PathEscape(db), url.PathEscape(table))
	err = c.do(ctx, http.MethodPost, path, map[string]any{"key": key, "value": raw}, &out)
	return out, err
}

// Get fetches a single record by key.
func (c *Client) Get(ctx context.Context, table, key string) (Record, error) {
	db, err := c.requireDatabase()
	if err != nil {
		return Record{}, err
	}
	var out Record
	path := fmt.Sprintf("/api/v1/databases/%s/tables/%s/records/%s", url.PathEscape(db), url.PathEscape(table), url.PathEscape(key))
	err = c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

// Update replaces an existing record's value.
func (c *Client) Update(ctx context.Context, table, key string, value any) (Record, error) {
	db, err := c.requireDatabase()
	if err != nil {
		return Record{}, err
	}
	raw, err := marshalValue(value)
	if err != nil {
		return Record{}, err
	}
	var out Record
	path := fmt.Sprintf("/api/v1/databases/%s/tables/%s/records/%s", url.PathEscape(db), url.PathEscape(table), url.PathEscape(key))
	err = c.do(ctx, http.MethodPut, path, map[string]any{"value": raw}, &out)
	return out, err
}

// Delete removes a record by key.
func (c *Client) Delete(ctx context.Context, table, key string) error {
	db, err := c.requireDatabase()
	if err != nil {
		return err
	}
	path := fmt.Sprintf("/api/v1/databases/%s/tables/%s/records/%s", url.PathEscape(db), url.PathEscape(table), url.PathEscape(key))
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

// Scan returns all records in table.
func (c *Client) Scan(ctx context.Context, table string) ([]Record, error) {
	db, err := c.requireDatabase()
	if err != nil {
		return nil, err
	}
	var out struct {
		Records []Record `json:"records"`
	}
	path := fmt.Sprintf("/api/v1/databases/%s/tables/%s/records", url.PathEscape(db), url.PathEscape(table))
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out.Records, nil
}

// Query executes a SQL statement against the currently selected database (or server-level if none is selected).
func (c *Client) Query(ctx context.Context, sqlText string) (QueryResult, error) {
	return c.QueryWithParams(ctx, sqlText)
}

// QueryWithParams executes a parameterized SQL statement ($1..$N or ?) against the selected database.
func (c *Client) QueryWithParams(ctx context.Context, sqlText string, params ...any) (QueryResult, error) {
	c.mu.RLock()
	db := c.database
	c.mu.RUnlock()

	payload := map[string]any{"sql": sqlText}
	if len(params) > 0 {
		payload["params"] = params
	}
	var out QueryResult
	var err error
	if db != "" {
		err = c.do(ctx, http.MethodPost, fmt.Sprintf("/api/v1/databases/%s/query", url.PathEscape(db)), payload, &out)
	} else {
		err = c.do(ctx, http.MethodPost, "/api/v1/query", payload, &out)
	}
	return out, err
}

// PrepareSQL parses and caches a parameterized SQL statement on the server.
func (c *Client) PrepareSQL(ctx context.Context, sqlText string) (PreparedStatement, error) {
	c.mu.RLock()
	db := c.database
	c.mu.RUnlock()

	var out PreparedStatement
	err := c.do(ctx, http.MethodPost, "/api/v1/prepared", map[string]string{
		"database": db,
		"sql":      sqlText,
	}, &out)
	return out, err
}

// ExecutePrepared executes a previously prepared SQL statement with positional parameters.
func (c *Client) ExecutePrepared(ctx context.Context, id string, params ...any) (QueryResult, error) {
	var body any
	if len(params) > 0 {
		body = map[string]any{"params": params}
	}
	var out QueryResult
	err := c.do(ctx, http.MethodPost, "/api/v1/prepared/"+url.PathEscape(id)+"/execute", body, &out)
	return out, err
}

// ClosePrepared closes and releases a server-side prepared statement handle.
func (c *Client) ClosePrepared(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/api/v1/prepared/"+url.PathEscape(id), nil, nil)
}

// ReplicationStatus fetches the server node's replication & high-availability status.
func (c *Client) ReplicationStatus(ctx context.Context) (ReplicationStatus, error) {
	var out ReplicationStatus
	err := c.do(ctx, http.MethodGet, "/api/v1/replication/status", nil, &out)
	return out, err
}

// BeginTransaction starts a new transaction on the server.
func (c *Client) BeginTransaction(ctx context.Context, isolationLevel string) (*Transaction, error) {
	var body any
	if strings.TrimSpace(isolationLevel) != "" {
		body = map[string]string{"isolation_level": isolationLevel}
	}
	var out Transaction
	if err := c.do(ctx, http.MethodPost, "/api/v1/transactions", body, &out); err != nil {
		return nil, err
	}
	out.client = c
	return &out, nil
}

// Query executes a SQL query inside this transaction.
func (t *Transaction) Query(ctx context.Context, sqlText string) (QueryResult, error) {
	db, err := t.client.requireDatabase()
	if err != nil {
		return QueryResult{}, err
	}
	var out QueryResult
	path := fmt.Sprintf("/api/v1/transactions/%d/query", t.ID)
	err = t.client.do(ctx, http.MethodPost, path, map[string]string{
		"database": db,
		"sql":      sqlText,
	}, &out)
	return out, err
}

// Commit commits the transaction.
func (t *Transaction) Commit(ctx context.Context) error {
	var out Transaction
	path := fmt.Sprintf("/api/v1/transactions/%d/commit", t.ID)
	if err := t.client.do(ctx, http.MethodPost, path, nil, &out); err != nil {
		return err
	}
	t.State = out.State
	return nil
}

// Rollback aborts the transaction.
func (t *Transaction) Rollback(ctx context.Context) error {
	var out Transaction
	path := fmt.Sprintf("/api/v1/transactions/%d/rollback", t.ID)
	if err := t.client.do(ctx, http.MethodPost, path, nil, &out); err != nil {
		return err
	}
	t.State = out.State
	return nil
}

func (c *Client) requireDatabase() (string, error) {
	c.mu.RLock()
	db := c.database
	c.mu.RUnlock()
	if db == "" {
		return "", errors.New("quickdb: no database selected; call UseDatabase or set Config.Database")
	}
	return db, nil
}

func (c *Client) do(ctx context.Context, method, path string, body any, dst any) error {
	var reqBody io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("quickdb: marshal request: %w", err)
		}
		reqBody = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reqBody)
	if err != nil {
		return fmt.Errorf("quickdb: build request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	c.mu.RLock()
	apiKey := c.apiKey
	token := c.token
	c.mu.RUnlock()

	if apiKey != "" {
		req.Header.Set("X-API-Key", apiKey)
	} else if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("quickdb: request failed: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("quickdb: read response: %w", err)
	}

	if resp.StatusCode >= 400 {
		var errEnv struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(respBytes, &errEnv) == nil && errEnv.Error.Message != "" {
			return &APIError{
				StatusCode: resp.StatusCode,
				Code:       errEnv.Error.Code,
				Message:    errEnv.Error.Message,
			}
		}
		return &APIError{
			StatusCode: resp.StatusCode,
			Message:    strings.TrimSpace(string(respBytes)),
		}
	}

	if dst != nil && len(bytes.TrimSpace(respBytes)) > 0 {
		if err := json.Unmarshal(respBytes, dst); err != nil {
			return fmt.Errorf("quickdb: decode response: %w", err)
		}
	}
	return nil
}

func marshalValue(v any) (json.RawMessage, error) {
	if raw, ok := v.(json.RawMessage); ok {
		return raw, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("quickdb: marshal value: %w", err)
	}
	return json.RawMessage(b), nil
}
