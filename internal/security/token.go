package security

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	qdberr "github.com/quickdb/quick-db/pkg/errors"
)

// TokenClaims carries authenticated identity and RBAC metadata inside a signed bearer token.
type TokenClaims struct {
	Subject          string   `json:"sub"`
	Role             string   `json:"role"`
	AllowedDatabases []string `json:"dbs"`
	IssuedAt         int64    `json:"iat"`
	ExpiresAt        int64    `json:"exp"`
}

// TokenManager signs and verifies HMAC-SHA256 bearer tokens.
type TokenManager struct {
	secret []byte
	ttl    time.Duration
}

// NewTokenManager creates a TokenManager using secretBytes (minimum 32 bytes recommended).
func NewTokenManager(secretBytes []byte, ttl time.Duration) (*TokenManager, error) {
	if len(secretBytes) < 16 {
		return nil, qdberr.Wrap(qdberr.CodeInvalidInput, "token signing secret must be at least 16 bytes", qdberr.ErrInvalidInput)
	}
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	sec := make([]byte, len(secretBytes))
	copy(sec, secretBytes)
	return &TokenManager{secret: sec, ttl: ttl}, nil
}

// LoadOrCreateSecret loads a persisted server signing secret or generates a new CSPRNG 32-byte key.
func LoadOrCreateSecret(secretPath, configured string) ([]byte, error) {
	if strings.TrimSpace(configured) != "" {
		return []byte(configured), nil
	}
	data, err := os.ReadFile(secretPath)
	if err == nil && len(data) >= 32 {
		return data, nil
	}
	if err := os.MkdirAll(filepath.Dir(secretPath), 0o700); err != nil {
		return nil, err
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	if err := os.WriteFile(secretPath, buf, 0o600); err != nil {
		return nil, err
	}
	return buf, nil
}

// Issue signs a bearer token for subject, role, and allowed databases.
func (tm *TokenManager) Issue(subject, role string, allowedDBs []string) (string, TokenClaims, error) {
	now := time.Now().UTC()
	claims := TokenClaims{
		Subject:          subject,
		Role:             role,
		AllowedDatabases: append([]string(nil), allowedDBs...),
		IssuedAt:         now.Unix(),
		ExpiresAt:        now.Add(tm.ttl).Unix(),
	}

	hdrBytes, _ := json.Marshal(map[string]string{"alg": "HS256", "typ": "QUICKDB"})
	payloadBytes, err := json.Marshal(claims)
	if err != nil {
		return "", TokenClaims{}, err
	}

	signingInput := base64.RawURLEncoding.EncodeToString(hdrBytes) + "." + base64.RawURLEncoding.EncodeToString(payloadBytes)
	mac := hmac.New(sha256.New, tm.secret)
	_, _ = mac.Write([]byte(signingInput))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return signingInput + "." + sig, claims, nil
}

// Verify validates signature and expiry, returning decoded TokenClaims.
func (tm *TokenManager) Verify(token string) (TokenClaims, error) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return TokenClaims{}, qdberr.Wrap(qdberr.CodeUnauthorized, "malformed bearer token", qdberr.ErrUnauthorized)
	}

	signingInput := parts[0] + "." + parts[1]
	mac := hmac.New(sha256.New, tm.secret)
	_, _ = mac.Write([]byte(signingInput))
	expectedSig := mac.Sum(nil)

	actualSig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(actualSig, expectedSig) {
		return TokenClaims{}, qdberr.Wrap(qdberr.CodeUnauthorized, "invalid bearer token signature", qdberr.ErrUnauthorized)
	}

	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return TokenClaims{}, qdberr.Wrap(qdberr.CodeUnauthorized, "corrupted token payload", qdberr.ErrUnauthorized)
	}

	var claims TokenClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return TokenClaims{}, qdberr.Wrap(qdberr.CodeUnauthorized, "invalid token claims", qdberr.ErrUnauthorized)
	}
	if time.Now().UTC().Unix() > claims.ExpiresAt {
		return TokenClaims{}, qdberr.Wrap(qdberr.CodeUnauthorized, "bearer token expired", qdberr.ErrUnauthorized)
	}
	return claims, nil
}
