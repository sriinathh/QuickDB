package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/quickdb/quick-db/internal/engine"
	"github.com/quickdb/quick-db/internal/server"
	"github.com/quickdb/quick-db/pkg/config"
)

func main() {
	cfg := config.DefaultConfig()
	if v := os.Getenv("QUICKDB_HOST"); v != "" {
		cfg.Host = v
	}
	if v := os.Getenv("QUICKDB_PORT"); v != "" {
		if p, err := strconv.Atoi(v); err == nil {
			cfg.Port = p
		}
	}
	if v := os.Getenv("QUICKDB_WIRE_PORT"); v != "" {
		if p, err := strconv.Atoi(v); err == nil {
			cfg.WirePort = p
		}
	}
	if v := os.Getenv("QUICKDB_DATA_DIR"); v != "" {
		cfg.DataDir = v
	}
	if v := os.Getenv("QUICKDB_AUTH_ENABLED"); strings.EqualFold(v, "true") || v == "1" {
		cfg.AuthEnabled = true
	}
	if v := os.Getenv("QUICKDB_AUTH_SECRET"); v != "" {
		cfg.AuthSecret = v
	}
	if v := os.Getenv("QUICKDB_TLS_CERT"); v != "" {
		cfg.TLSCertFile = v
	}
	if v := os.Getenv("QUICKDB_TLS_KEY"); v != "" {
		cfg.TLSKeyFile = v
	}
	if v := os.Getenv("QUICKDB_RATE_LIMIT_RPS"); v != "" {
		if rps, err := strconv.ParseFloat(v, 64); err == nil {
			cfg.RateLimitRPS = rps
		}
	}
	if v := os.Getenv("QUICKDB_ENCRYPTION_AT_REST"); strings.EqualFold(v, "true") || v == "1" {
		cfg.EncryptAtRest = true
	}
	if v := os.Getenv("QUICKDB_ENCRYPTION_KEY"); v != "" {
		cfg.EncryptionKeyHex = v
	}
	if v := os.Getenv("QUICKDB_NODE_ROLE"); v != "" {
		cfg.NodeRole = v
	}
	if v := os.Getenv("QUICKDB_PRIMARY_URL"); v != "" {
		cfg.PrimaryURL = v
	}
	if v := os.Getenv("QUICKDB_STUDIO_DIR"); v != "" {
		cfg.StudioDir = v
	}

	flag.StringVar(&cfg.Host, "host", cfg.Host, "HTTP listen host")
	flag.IntVar(&cfg.Port, "port", cfg.Port, "HTTP listen port")
	flag.IntVar(&cfg.WirePort, "wire-port", cfg.WirePort, "Native SWP1 binary wire TCP port (0 disables)")
	flag.StringVar(&cfg.StudioDir, "studio-dir", cfg.StudioDir, "Directory containing compiled QuickDB Studio UI assets")
	flag.StringVar(&cfg.DataDir, "data-dir", cfg.DataDir, "Directory for persistent QuickDB data and WAL files")
	flag.BoolVar(&cfg.SyncOnWrite, "sync", cfg.SyncOnWrite, "Fsync WAL and data files on every write")
	flag.IntVar(&cfg.BufferPoolCapacity, "buffer-capacity", cfg.BufferPoolCapacity, "Max cached records in the LRU buffer pool")
	flag.BoolVar(&cfg.AuthEnabled, "auth", cfg.AuthEnabled, "Require authentication and RBAC for API endpoints")
	flag.StringVar(&cfg.TLSCertFile, "tls-cert", cfg.TLSCertFile, "Path to TLS certificate PEM file")
	flag.StringVar(&cfg.TLSKeyFile, "tls-key", cfg.TLSKeyFile, "Path to TLS private key PEM file")
	flag.Float64Var(&cfg.RateLimitRPS, "rate-limit-rps", cfg.RateLimitRPS, "Max requests/sec per IP (0 disables)")
	flag.BoolVar(&cfg.EncryptAtRest, "encrypt-at-rest", cfg.EncryptAtRest, "Enable AES-256-GCM encryption for table storage at rest")
	flag.StringVar(&cfg.EncryptionKeyHex, "encryption-key", cfg.EncryptionKeyHex, "64-char hex AES-256 master key (auto-generated if omitted)")
	flag.StringVar(&cfg.NodeRole, "role", cfg.NodeRole, "Node replication role: standalone, primary, or replica")
	flag.StringVar(&cfg.PrimaryURL, "primary-url", cfg.PrimaryURL, "Primary node base URL when -role=replica")
	flag.Parse()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	eng, err := engine.Open(cfg)
	if err != nil {
		logger.Error("failed to open QuickDB engine", "error", err)
		os.Exit(1)
	}

	srv, err := server.New(cfg, eng, logger)
	if err != nil {
		_ = eng.Close()
		logger.Error("failed to initialize QuickDB server", "error", err)
		os.Exit(1)
	}

	// Optional environment-driven initial admin bootstrap (never hardcoded).
	if adminUser, adminPass := os.Getenv("QUICKDB_ADMIN_USER"), os.Getenv("QUICKDB_ADMIN_PASSWORD"); adminUser != "" && adminPass != "" && !srv.AuthManager().HasUsers() {
		if _, err := srv.AuthManager().BootstrapAdmin(adminUser, adminPass); err != nil {
			logger.Error("failed initial admin bootstrap", "error", err)
			_ = eng.Close()
			os.Exit(1)
		}
		logger.Info("bootstrapped initial admin user from environment", "username", adminUser)
	}

	if err := srv.Start(); err != nil {
		_ = eng.Close()
		logger.Error("failed to start QuickDB server", "error", err)
		os.Exit(1)
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	sig := <-sigCh
	logger.Info("shutdown signal received", "signal", sig.String())

	ctx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()

	if err := srv.Shutdown(ctx); err != nil {
		logger.Error("http server shutdown error", "error", err)
	}
	if err := eng.Close(); err != nil {
		logger.Error("engine close error", "error", err)
		os.Exit(1)
	}
	logger.Info("quickdb-server stopped cleanly")
}
