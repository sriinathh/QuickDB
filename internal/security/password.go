package security

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"

	sonaerr "github.com/sonadb/sona-db/pkg/errors"
)

// Argon2idParams configures Argon2id key derivation cost parameters.
type Argon2idParams struct {
	MemoryKB    uint32
	Iterations  uint32
	Parallelism uint8
	SaltLength  uint32
	KeyLength   uint32
}

// DefaultArgon2idParams provides OWASP-aligned Argon2id hashing defaults.
func DefaultArgon2idParams() Argon2idParams {
	return Argon2idParams{
		MemoryKB:    64 * 1024,
		Iterations:  3,
		Parallelism: 2,
		SaltLength:  16,
		KeyLength:   32,
	}
}

// HashPassword hashes a plaintext password with Argon2id and a CSPRNG salt,
// returning a PHC-encoded hash string.
func HashPassword(password string, params Argon2idParams) (string, error) {
	if len(password) < 8 {
		return "", sonaerr.Wrap(sonaerr.CodeInvalidInput, "password must be at least 8 characters", sonaerr.ErrInvalidInput)
	}
	if params.SaltLength == 0 {
		params.SaltLength = 16
	}
	if params.KeyLength == 0 {
		params.KeyLength = 32
	}
	if params.MemoryKB == 0 {
		params.MemoryKB = 64 * 1024
	}
	if params.Iterations == 0 {
		params.Iterations = 3
	}
	if params.Parallelism == 0 {
		params.Parallelism = 2
	}

	salt := make([]byte, params.SaltLength)
	if _, err := rand.Read(salt); err != nil {
		return "", sonaerr.Wrap(sonaerr.CodeInternal, "failed to generate password salt", err)
	}

	hash := argon2.IDKey([]byte(password), salt, params.Iterations, params.MemoryKB, params.Parallelism, params.KeyLength)
	b64Salt := base64.RawStdEncoding.EncodeToString(salt)
	b64Hash := base64.RawStdEncoding.EncodeToString(hash)

	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, params.MemoryKB, params.Iterations, params.Parallelism, b64Salt, b64Hash), nil
}

// VerifyPassword verifies a plaintext password against a PHC-encoded Argon2id hash in constant time.
func VerifyPassword(password, encodedHash string) (bool, error) {
	parts := strings.Split(encodedHash, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, sonaerr.Wrap(sonaerr.CodeInvalidInput, "invalid Argon2id hash format", sonaerr.ErrInvalidInput)
	}

	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false, sonaerr.Wrap(sonaerr.CodeInvalidInput, "unsupported Argon2id version", sonaerr.ErrInvalidInput)
	}

	var mem uint32
	var iter uint32
	var par uint8
	for _, kv := range strings.Split(parts[3], ",") {
		pair := strings.SplitN(kv, "=", 2)
		if len(pair) != 2 {
			return false, sonaerr.Wrap(sonaerr.CodeInvalidInput, "invalid Argon2id parameter string", sonaerr.ErrInvalidInput)
		}
		v, err := strconv.ParseUint(pair[1], 10, 32)
		if err != nil {
			return false, sonaerr.Wrap(sonaerr.CodeInvalidInput, "invalid Argon2id parameter value", sonaerr.ErrInvalidInput)
		}
		switch pair[0] {
		case "m":
			mem = uint32(v)
		case "t":
			iter = uint32(v)
		case "p":
			par = uint8(v)
		}
	}

	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false, sonaerr.Wrap(sonaerr.CodeInvalidInput, "invalid Argon2id salt", sonaerr.ErrInvalidInput)
	}
	expectedHash, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return false, sonaerr.Wrap(sonaerr.CodeInvalidInput, "invalid Argon2id digest", sonaerr.ErrInvalidInput)
	}

	computed := argon2.IDKey([]byte(password), salt, iter, mem, par, uint32(len(expectedHash)))
	return subtle.ConstantTimeCompare(computed, expectedHash) == 1, nil
}
