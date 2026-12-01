package config

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	sonaerr "github.com/sonadb/sona-db/pkg/errors"
)

const (
	DefaultHost               = "127.0.0.1"
	DefaultPort               = 7070
	DefaultDataDir            = "./data"
	DefaultBufferPoolCapacity = 4096
	DefaultShutdownTimeout    = 10 * time.Second
	DefaultReadTimeout        = 15 * time.Second
	DefaultWriteTimeout       = 15 * time.Second
	DefaultLockTimeout        = 5 * time.Second
	DefaultTokenTTL           = 24 * time.Hour
)

// Config holds runtime settings for the SONA DB core engine, transactions, security, and HTTP server.
type Config struct {
	DataDir            string
	Host               string
	Port               int
	WirePort           int // Native SWP1 TCP wire protocol port (0 disables)
	StudioDir          string // Optional path to compiled SONA Studio dist assets (defaults to dashboard/dist if present)
	SyncOnWrite        bool
	BufferPoolCapacity int
	ShutdownTimeout    time.Duration
	ReadTimeout        time.Duration
	WriteTimeout       time.Duration
	LockTimeout        time.Duration

	// Security & Authentication
	AuthEnabled      bool
	AuthSecret       string
	TokenTTL         time.Duration
	TLSCertFile      string
	TLSKeyFile       string
	RateLimitRPS     float64
	RateLimitBurst   int
	EncryptAtRest    bool
	EncryptionKeyHex string

	// Replication & High Availability
	NodeRole            string // "standalone", "primary", "replica"
	PrimaryURL          string
	ReplicationInterval time.Duration
}

// DefaultConfig returns a production-safe baseline configuration.
func DefaultConfig() Config {
	return Config{
		DataDir:            DefaultDataDir,
		Host:               DefaultHost,
		Port:               DefaultPort,
		SyncOnWrite:        true,
		BufferPoolCapacity: DefaultBufferPoolCapacity,
		ShutdownTimeout:    DefaultShutdownTimeout,
		ReadTimeout:        DefaultReadTimeout,
		WriteTimeout:       DefaultWriteTimeout,
		LockTimeout:        DefaultLockTimeout,
		TokenTTL:           DefaultTokenTTL,
		NodeRole:           "standalone",
		ReplicationInterval: 1 * time.Second,
	}
}

// Validate checks configuration invariants and returns a structured error on invalid values.
func (c Config) Validate() error {
	if strings.TrimSpace(c.DataDir) == "" {
		return sonaerr.Wrap(sonaerr.CodeInvalidInput, "data directory must not be empty", sonaerr.ErrInvalidInput)
	}
	if c.Port < 0 || c.Port > 65535 {
		return sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("invalid port %d", c.Port), sonaerr.ErrInvalidInput)
	}
	if c.WirePort < 0 || c.WirePort > 65535 {
		return sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("invalid wire port %d", c.WirePort), sonaerr.ErrInvalidInput)
	}
	if c.BufferPoolCapacity < 0 {
		return sonaerr.Wrap(sonaerr.CodeInvalidInput, "buffer pool capacity must be non-negative", sonaerr.ErrInvalidInput)
	}
	if c.ShutdownTimeout < 0 || c.ReadTimeout < 0 || c.WriteTimeout < 0 || c.LockTimeout < 0 {
		return sonaerr.Wrap(sonaerr.CodeInvalidInput, "timeouts must be non-negative", sonaerr.ErrInvalidInput)
	}
	if (c.TLSCertFile == "") != (c.TLSKeyFile == "") {
		return sonaerr.Wrap(sonaerr.CodeInvalidInput, "both TLSCertFile and TLSKeyFile must be specified together", sonaerr.ErrInvalidInput)
	}
	return nil
}

// Address returns the host:port string for binding the HTTP server listener.
func (c Config) Address() string {
	return net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
}

// WireAddress returns the host:wirePort string for binding the native binary wire listener.
func (c Config) WireAddress() string {
	return net.JoinHostPort(c.Host, strconv.Itoa(c.WirePort))
}
