package security

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	sonaerr "github.com/sonadb/sona-db/pkg/errors"
)

// AtRestCipher encrypts and authenticates record payloads using AES-256-GCM.
type AtRestCipher struct {
	aead cipher.AEAD
}

// NewAtRestCipher constructs an AES-256-GCM cipher from a 32-byte master key.
func NewAtRestCipher(key []byte) (*AtRestCipher, error) {
	if len(key) != 32 {
		return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("encryption key must be 32 bytes, got %d", len(key)), sonaerr.ErrInvalidInput)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, sonaerr.Wrap(sonaerr.CodeInternal, "failed to initialize AES cipher", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, sonaerr.Wrap(sonaerr.CodeInternal, "failed to initialize GCM", err)
	}
	return &AtRestCipher{aead: aead}, nil
}

// LoadOrCreateMasterKey loads a 32-byte key from hexEnvKey or keyPath, or generates and persists a CSPRNG key.
func LoadOrCreateMasterKey(keyPath, hexEnvKey string) ([]byte, error) {
	if trimmed := strings.TrimSpace(hexEnvKey); trimmed != "" {
		raw, err := hex.DecodeString(trimmed)
		if err != nil || len(raw) != 32 {
			return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, "SONA_ENCRYPTION_KEY must be a 64-char hex string (32 bytes)", sonaerr.ErrInvalidInput)
		}
		return raw, nil
	}
	data, err := os.ReadFile(keyPath)
	if err == nil && len(data) == 32 {
		return data, nil
	}
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		return nil, sonaerr.Wrap(sonaerr.CodeInternal, "failed to create security key directory", err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, sonaerr.Wrap(sonaerr.CodeInternal, "failed to generate master encryption key", err)
	}
	if err := os.WriteFile(keyPath, key, 0o600); err != nil {
		return nil, sonaerr.Wrap(sonaerr.CodeInternal, "failed to persist master encryption key", err)
	}
	return key, nil
}

// Encrypt seals plaintext using a fresh random 12-byte GCM nonce, returning nonce || ciphertext.
func (c *AtRestCipher) Encrypt(plaintext []byte) ([]byte, error) {
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, sonaerr.Wrap(sonaerr.CodeInternal, "failed to generate GCM nonce", err)
	}
	sealed := c.aead.Seal(nonce, nonce, plaintext, nil)
	return sealed, nil
}

// Decrypt authenticates and decrypts nonce || ciphertext produced by Encrypt.
func (c *AtRestCipher) Decrypt(payload []byte) ([]byte, error) {
	ns := c.aead.NonceSize()
	if len(payload) < ns {
		return nil, sonaerr.Wrap(sonaerr.CodeCorruptedData, "encrypted payload shorter than nonce", sonaerr.ErrCorruptedData)
	}
	nonce := payload[:ns]
	ciphertext := payload[ns:]
	plain, err := c.aead.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, sonaerr.Wrap(sonaerr.CodeCorruptedData, "at-rest decryption/authentication failed", sonaerr.ErrCorruptedData)
	}
	return plain, nil
}
