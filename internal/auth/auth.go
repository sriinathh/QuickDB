package auth

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sonadb/sona-db/internal/security"
	sonaerr "github.com/sonadb/sona-db/pkg/errors"
)

// Role defines a coarse RBAC role assigned to a user or API key.
type Role string

const (
	RoleAdmin     Role = "admin"
	RoleDeveloper Role = "developer"
	RoleReadOnly  Role = "readonly"
)

// Action defines a database or administrative operation class checked by RBAC.
type Action string

const (
	ActionRead  Action = "read"
	ActionWrite Action = "write"
	ActionDDL   Action = "ddl"
	ActionAdmin Action = "admin"
)

// ParseRole validates and normalizes a role string.
func ParseRole(raw string) (Role, error) {
	switch Role(strings.ToLower(strings.TrimSpace(raw))) {
	case RoleAdmin:
		return RoleAdmin, nil
	case RoleDeveloper:
		return RoleDeveloper, nil
	case RoleReadOnly:
		return RoleReadOnly, nil
	default:
		return "", sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("invalid role %q; allowed: admin, developer, readonly", raw), sonaerr.ErrInvalidInput)
	}
}

// User represents a persisted database user account (storing only an Argon2id hash).
type User struct {
	Username         string    `json:"username"`
	PasswordHash     string    `json:"password_hash,omitempty"`
	Role             Role      `json:"role"`
	AllowedDatabases []string  `json:"allowed_databases"`
	Disabled         bool      `json:"disabled,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
}

// APIKey represents a persisted API key metadata record (storing only SHA-256 hash).
type APIKey struct {
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	Prefix           string    `json:"prefix"`
	KeyHash          string    `json:"key_hash,omitempty"`
	Owner            string    `json:"owner"`
	Role             Role      `json:"role"`
	AllowedDatabases []string  `json:"allowed_databases"`
	Revoked          bool      `json:"revoked,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
}

// Principal describes the authenticated caller identity attached to a request context.
type Principal struct {
	Subject          string   `json:"subject"`
	Role             Role     `json:"role"`
	AllowedDatabases []string `json:"allowed_databases"`
	AuthMethod       string   `json:"auth_method"`
	KeyID            string   `json:"key_id,omitempty"`
}

type authStore struct {
	Users   map[string]User   `json:"users"`
	APIKeys map[string]APIKey `json:"api_keys"`
}

// Manager manages Argon2id users, API keys, bearer tokens, and RBAC database isolation.
type Manager struct {
	mu           sync.RWMutex
	storePath    string
	tokens       *security.TokenManager
	argonParams  security.Argon2idParams
	users        map[string]User
	apiKeysByID  map[string]APIKey
	apiKeysByHash map[string]string // keyHash -> keyID
}

// Open initializes the auth Manager, loading persisted users/API keys from dataDir/security/auth.json.
func Open(dataDir string, configuredSecret string, tokenTTL time.Duration) (*Manager, error) {
	secDir := filepath.Join(dataDir, "security")
	if err := os.MkdirAll(secDir, 0o700); err != nil {
		return nil, sonaerr.Wrap(sonaerr.CodeInternal, "failed to create security directory", err)
	}

	secret, err := security.LoadOrCreateSecret(filepath.Join(secDir, "token.key"), configuredSecret)
	if err != nil {
		return nil, sonaerr.Wrap(sonaerr.CodeInternal, "failed to initialize token signing secret", err)
	}
	tm, err := security.NewTokenManager(secret, tokenTTL)
	if err != nil {
		return nil, err
	}

	m := &Manager{
		storePath:     filepath.Join(secDir, "auth.json"),
		tokens:        tm,
		argonParams:   security.DefaultArgon2idParams(),
		users:         make(map[string]User),
		apiKeysByID:   make(map[string]APIKey),
		apiKeysByHash: make(map[string]string),
	}

	if err := m.load(); err != nil {
		return nil, err
	}
	return m, nil
}

// SetArgon2idParams overrides hashing cost parameters (useful for fast unit tests).
func (m *Manager) SetArgon2idParams(p security.Argon2idParams) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.argonParams = p
}

// HasUsers reports whether at least one user account exists.
func (m *Manager) HasUsers() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.users) > 0
}

// BootstrapAdmin creates the initial administrator account when no users exist yet.
func (m *Manager) BootstrapAdmin(username, password string) (User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if len(m.users) > 0 {
		return User{}, sonaerr.Wrap(sonaerr.CodeForbidden, "initial admin bootstrap already completed", sonaerr.ErrForbidden)
	}
	return m.createUserLocked(username, password, RoleAdmin, []string{"*"})
}

// CreateUser creates a new user with an Argon2id password hash and database permissions.
func (m *Manager) CreateUser(username, password string, role Role, allowedDBs []string) (User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.createUserLocked(username, password, role, allowedDBs)
}

func (m *Manager) createUserLocked(username, password string, role Role, allowedDBs []string) (User, error) {
	username = strings.TrimSpace(username)
	if len(username) < 2 || len(username) > 64 {
		return User{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, "username must be 2 to 64 characters", sonaerr.ErrInvalidInput)
	}
	if _, exists := m.users[username]; exists {
		return User{}, sonaerr.Wrap(sonaerr.CodeAlreadyExists, fmt.Sprintf("user %q already exists", username), sonaerr.ErrAlreadyExists)
	}
	if _, err := ParseRole(string(role)); err != nil {
		return User{}, err
	}

	hash, err := security.HashPassword(password, m.argonParams)
	if err != nil {
		return User{}, err
	}

	dbs := normalizeAllowedDBs(role, allowedDBs)
	u := User{
		Username:         username,
		PasswordHash:     hash,
		Role:             role,
		AllowedDatabases: dbs,
		CreatedAt:        time.Now().UTC(),
	}
	m.users[username] = u
	if err := m.saveLocked(); err != nil {
		delete(m.users, username)
		return User{}, err
	}

	u.PasswordHash = ""
	return u, nil
}

// DeleteUser removes a user account and revokes API keys owned by that user.
func (m *Manager) DeleteUser(username string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, exists := m.users[username]; !exists {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("user %q not found", username), sonaerr.ErrNotFound)
	}
	delete(m.users, username)
	for id, k := range m.apiKeysByID {
		if k.Owner == username {
			k.Revoked = true
			m.apiKeysByID[id] = k
		}
	}
	return m.saveLocked()
}

// GrantDatabaseAccess adds dbName to username's AllowedDatabases list.
func (m *Manager) GrantDatabaseAccess(username, dbName string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	u, exists := m.users[username]
	if !exists {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("user %q not found", username), sonaerr.ErrNotFound)
	}
	for _, existing := range u.AllowedDatabases {
		if existing == "*" || existing == dbName {
			return nil
		}
	}
	u.AllowedDatabases = append(u.AllowedDatabases, dbName)
	m.users[username] = u
	return m.saveLocked()
}

// RevokeDatabaseAccess removes dbName from all users' AllowedDatabases lists.
func (m *Manager) RevokeDatabaseAccess(dbName string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for uname, u := range m.users {
		filtered := make([]string, 0, len(u.AllowedDatabases))
		changed := false
		for _, existing := range u.AllowedDatabases {
			if existing == dbName {
				changed = true
				continue
			}
			filtered = append(filtered, existing)
		}
		if changed {
			u.AllowedDatabases = filtered
			m.users[uname] = u
		}
	}
	return m.saveLocked()
}

// ListUsers returns all users with password hashes stripped.
func (m *Manager) ListUsers() []User {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]User, 0, len(m.users))
	for _, u := range m.users {
		u.PasswordHash = ""
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Username < out[j].Username })
	return out
}

// AuthenticatePassword verifies username and password via Argon2id and issues a signed bearer token.
func (m *Manager) AuthenticatePassword(username, password string) (Principal, string, error) {
	m.mu.RLock()
	u, exists := m.users[strings.TrimSpace(username)]
	m.mu.RUnlock()

	if !exists || u.Disabled {
		return Principal{}, "", sonaerr.Wrap(sonaerr.CodeUnauthorized, "invalid username or password", sonaerr.ErrUnauthorized)
	}
	ok, err := security.VerifyPassword(password, u.PasswordHash)
	if err != nil || !ok {
		return Principal{}, "", sonaerr.Wrap(sonaerr.CodeUnauthorized, "invalid username or password", sonaerr.ErrUnauthorized)
	}

	token, _, err := m.tokens.Issue(u.Username, string(u.Role), u.AllowedDatabases)
	if err != nil {
		return Principal{}, "", sonaerr.Wrap(sonaerr.CodeInternal, "failed to sign session token", err)
	}

	return Principal{
		Subject:          u.Username,
		Role:             u.Role,
		AllowedDatabases: append([]string(nil), u.AllowedDatabases...),
		AuthMethod:       "bearer",
	}, token, nil
}

// AuthenticateToken validates a bearer token and verifies the user remains active.
func (m *Manager) AuthenticateToken(token string) (Principal, error) {
	claims, err := m.tokens.Verify(token)
	if err != nil {
		return Principal{}, err
	}

	m.mu.RLock()
	u, exists := m.users[claims.Subject]
	m.mu.RUnlock()
	if !exists || u.Disabled {
		return Principal{}, sonaerr.Wrap(sonaerr.CodeUnauthorized, "user account is missing or disabled", sonaerr.ErrUnauthorized)
	}

	return Principal{
		Subject:          u.Username,
		Role:             u.Role,
		AllowedDatabases: append([]string(nil), u.AllowedDatabases...),
		AuthMethod:       "bearer",
	}, nil
}

// CreateAPIKey generates a new API key scoped to role and allowedDBs, returning metadata and the one-time plaintext key.
func (m *Manager) CreateAPIKey(owner, name string, role Role, allowedDBs []string) (APIKey, string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 64 {
		return APIKey{}, "", sonaerr.Wrap(sonaerr.CodeInvalidInput, "API key name must be 1 to 64 characters", sonaerr.ErrInvalidInput)
	}
	if _, err := ParseRole(string(role)); err != nil {
		return APIKey{}, "", err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if owner != "anonymous" {
		if _, exists := m.users[owner]; !exists {
			return APIKey{}, "", sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("owner user %q not found", owner), sonaerr.ErrNotFound)
		}
	}

	plaintext, prefix, keyHash, err := security.GenerateAPIKey()
	if err != nil {
		return APIKey{}, "", err
	}
	id, err := security.GenerateID("key", 8)
	if err != nil {
		return APIKey{}, "", err
	}

	rec := APIKey{
		ID:               id,
		Name:             name,
		Prefix:           prefix,
		KeyHash:          keyHash,
		Owner:            owner,
		Role:             role,
		AllowedDatabases: normalizeAllowedDBs(role, allowedDBs),
		CreatedAt:        time.Now().UTC(),
	}
	m.apiKeysByID[id] = rec
	m.apiKeysByHash[keyHash] = id

	if err := m.saveLocked(); err != nil {
		delete(m.apiKeysByID, id)
		delete(m.apiKeysByHash, keyHash)
		return APIKey{}, "", err
	}

	rec.KeyHash = ""
	return rec, plaintext, nil
}

// RevokeAPIKey revokes an API key by ID. Non-admins may only revoke keys they own.
func (m *Manager) RevokeAPIKey(id string, actor Principal) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	k, exists := m.apiKeysByID[id]
	if !exists {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("API key %q not found", id), sonaerr.ErrNotFound)
	}
	if actor.Role != RoleAdmin && k.Owner != actor.Subject {
		return sonaerr.Wrap(sonaerr.CodeForbidden, "cannot revoke another user's API key", sonaerr.ErrForbidden)
	}
	k.Revoked = true
	m.apiKeysByID[id] = k
	return m.saveLocked()
}

// ListAPIKeys lists API key metadata (hashes stripped) visible to actor.
func (m *Manager) ListAPIKeys(actor Principal) []APIKey {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]APIKey, 0, len(m.apiKeysByID))
	for _, k := range m.apiKeysByID {
		if actor.Role != RoleAdmin && k.Owner != actor.Subject {
			continue
		}
		k.KeyHash = ""
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// AuthenticateAPIKey verifies a plaintext API key and returns its Principal.
func (m *Manager) AuthenticateAPIKey(plaintext string) (Principal, error) {
	hash := security.HashAPIKey(plaintext)

	m.mu.RLock()
	id, ok := m.apiKeysByHash[hash]
	var k APIKey
	var owner User
	var ownerExists bool
	if ok {
		k = m.apiKeysByID[id]
		if k.Owner == "anonymous" {
			ownerExists = true
		} else {
			owner, ownerExists = m.users[k.Owner]
		}
	}
	m.mu.RUnlock()

	if !ok || k.Revoked || !ownerExists || owner.Disabled || !security.VerifyAPIKey(plaintext, k.KeyHash) {
		return Principal{}, sonaerr.Wrap(sonaerr.CodeUnauthorized, "invalid or revoked API key", sonaerr.ErrUnauthorized)
	}

	return Principal{
		Subject:          k.Owner,
		Role:             k.Role,
		AllowedDatabases: append([]string(nil), k.AllowedDatabases...),
		AuthMethod:       "api_key",
		KeyID:            k.ID,
	}, nil
}

// Authorize enforces RBAC role permissions and database-level tenant isolation.
func Authorize(p Principal, database string, action Action) error {
	switch p.Role {
	case RoleAdmin:
		// Admin may perform all actions, scoped to AllowedDatabases.
	case RoleDeveloper:
		if action == ActionAdmin {
			return sonaerr.Wrap(sonaerr.CodeForbidden, "admin role required for this operation", sonaerr.ErrForbidden)
		}
	case RoleReadOnly:
		if action != ActionRead {
			return sonaerr.Wrap(sonaerr.CodeForbidden, "readonly role cannot perform mutations or administrative operations", sonaerr.ErrForbidden)
		}
	default:
		return sonaerr.Wrap(sonaerr.CodeForbidden, "insufficient permissions", sonaerr.ErrForbidden)
	}

	if database != "" && !allowsDatabase(p.AllowedDatabases, database) {
		return sonaerr.Wrap(sonaerr.CodeForbidden, fmt.Sprintf("access denied for database %q", database), sonaerr.ErrForbidden)
	}
	return nil
}

func allowsDatabase(allowed []string, target string) bool {
	for _, db := range allowed {
		if db == "*" || db == target {
			return true
		}
	}
	return false
}

func normalizeAllowedDBs(role Role, dbs []string) []string {
	if len(dbs) == 0 && role == RoleAdmin {
		return []string{"*"}
	}
	seen := make(map[string]struct{}, len(dbs))
	out := make([]string, 0, len(dbs))
	for _, d := range dbs {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		if _, dup := seen[d]; dup {
			continue
		}
		seen[d] = struct{}{}
		out = append(out, d)
	}
	return out
}

func (m *Manager) load() error {
	data, err := os.ReadFile(m.storePath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to read auth store", err)
	}
	var st authStore
	if err := json.Unmarshal(data, &st); err != nil {
		return sonaerr.Wrap(sonaerr.CodeCorruptedData, "corrupted auth store", sonaerr.ErrCorruptedData)
	}
	if st.Users != nil {
		m.users = st.Users
	}
	if st.APIKeys != nil {
		m.apiKeysByID = st.APIKeys
		for id, k := range m.apiKeysByID {
			m.apiKeysByHash[k.KeyHash] = id
		}
	}
	return nil
}

func (m *Manager) saveLocked() error {
	st := authStore{
		Users:   m.users,
		APIKeys: m.apiKeysByID,
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to encode auth store", err)
	}
	tmp := m.storePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to write temp auth store", err)
	}
	if err := os.Rename(tmp, m.storePath); err != nil {
		_ = os.Remove(tmp)
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to swap auth store", err)
	}
	return nil
}
