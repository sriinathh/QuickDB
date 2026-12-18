package security

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"

	qdberr "github.com/quickdb/quick-db/pkg/errors"
)

const apiKeyPrefix = "quickdb_live_"

// GenerateAPIKey creates a high-entropy API key, returning (plaintextKey, keyPrefix, sha256HexHash, error).
// The plaintext key is shown once at creation and must never be persisted.
func GenerateAPIKey() (string, string, string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", "", qdberr.Wrap(qdberr.CodeInternal, "failed to generate API key entropy", err)
	}
	secret := base64.RawURLEncoding.EncodeToString(raw)
	plaintext := apiKeyPrefix + secret
	prefix := plaintext
	if len(prefix) > 18 {
		prefix = prefix[:18]
	}
	return plaintext, prefix, HashAPIKey(plaintext), nil
}

// HashAPIKey computes the SHA-256 hex digest of an API key for secure storage and lookup.
func HashAPIKey(plaintext string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(plaintext)))
	return hex.EncodeToString(sum[:])
}

// VerifyAPIKey compares a candidate plaintext API key against a stored SHA-256 hex digest in constant time.
func VerifyAPIKey(plaintext, expectedHexHash string) bool {
	if !strings.HasPrefix(plaintext, apiKeyPrefix) {
		return false
	}
	actual := HashAPIKey(plaintext)
	return subtle.ConstantTimeCompare([]byte(actual), []byte(expectedHexHash)) == 1
}

// GenerateID produces a random hex identifier of byteLen bytes.
func GenerateID(prefix string, byteLen int) (string, error) {
	buf := make([]byte, byteLen)
	if _, err := rand.Read(buf); err != nil {
		return "", qdberr.Wrap(qdberr.CodeInternal, "failed to generate identifier", err)
	}
	return fmt.Sprintf("%s_%s", prefix, hex.EncodeToString(buf)), nil
}
