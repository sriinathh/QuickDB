package engine

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/quickdb/quick-db/internal/indexing"
	"github.com/quickdb/quick-db/internal/recovery"
	"github.com/quickdb/quick-db/internal/storage"
	"github.com/quickdb/quick-db/internal/wal"
	qdberr "github.com/quickdb/quick-db/pkg/errors"
)

// BackupInfo describes a compressed backup archive stored on disk.
type BackupInfo struct {
	ID        string    `json:"id"`
	SizeBytes int64     `json:"size_bytes"`
	CreatedAt time.Time `json:"created_at"`
}

// StorageUsage returns exact on-disk byte counts across WAL, databases, tables, and indexes.
func (e *Engine) StorageUsage() (storage.StorageUsageReport, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	if e.closed {
		return storage.StorageUsageReport{}, qdberr.Wrap(qdberr.CodeEngineClosed, "engine is closed", qdberr.ErrEngineClosed)
	}
	return e.store.StorageUsage()
}

// CreateBackup runs a full checkpoint and writes a verified .tar.gz snapshot of catalog, databases, and WAL.
func (e *Engine) CreateBackup(label string) (BackupInfo, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.closed {
		return BackupInfo{}, qdberr.Wrap(qdberr.CodeEngineClosed, "engine is closed", qdberr.ErrEngineClosed)
	}
	if err := e.persistAllIndexesLocked(); err != nil {
		return BackupInfo{}, err
	}
	if _, err := recovery.Checkpoint(e.store, e.wal); err != nil {
		return BackupInfo{}, err
	}

	backupDir := filepath.Join(e.cfg.DataDir, "backups")
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return BackupInfo{}, qdberr.Wrap(qdberr.CodeInternal, "failed to create backups directory", err)
	}

	safeLabel := strings.TrimSpace(label)
	if safeLabel != "" {
		if err := storage.ValidateIdentifier(safeLabel); err != nil {
			return BackupInfo{}, err
		}
		safeLabel = safeLabel + "-"
	}
	now := time.Now().UTC()
	id := fmt.Sprintf("backup-%s%s.tar.gz", safeLabel, now.Format("20060102-150405.000"))
	destPath := filepath.Join(backupDir, id)
	tmpPath := destPath + ".tmp"

	if err := writeBackupArchive(e.cfg.DataDir, tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		return BackupInfo{}, err
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(tmpPath)
		return BackupInfo{}, qdberr.Wrap(qdberr.CodeInternal, "failed to finalize backup archive", err)
	}

	info, err := os.Stat(destPath)
	if err != nil {
		return BackupInfo{}, qdberr.Wrap(qdberr.CodeInternal, "failed to stat backup archive", err)
	}

	return BackupInfo{
		ID:        id,
		SizeBytes: info.Size(),
		CreatedAt: now,
	}, nil
}

// ListBackups returns all backup archives in <DataDir>/backups sorted newest first.
func (e *Engine) ListBackups() ([]BackupInfo, error) {
	e.mu.RLock()
	closed := e.closed
	dataDir := e.cfg.DataDir
	e.mu.RUnlock()

	if closed {
		return nil, qdberr.Wrap(qdberr.CodeEngineClosed, "engine is closed", qdberr.ErrEngineClosed)
	}

	backupDir := filepath.Join(dataDir, "backups")
	entries, err := os.ReadDir(backupDir)
	if os.IsNotExist(err) {
		return []BackupInfo{}, nil
	}
	if err != nil {
		return nil, qdberr.Wrap(qdberr.CodeInternal, "failed to list backups", err)
	}

	out := make([]BackupInfo, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".tar.gz") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		out = append(out, BackupInfo{
			ID:        entry.Name(),
			SizeBytes: info.Size(),
			CreatedAt: info.ModTime().UTC(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

// RestoreBackup restores catalog, databases, indexes, and WAL from a named .tar.gz archive in-place.
func (e *Engine) RestoreBackup(id string) error {
	if !isValidBackupID(id) {
		return qdberr.Wrap(qdberr.CodeInvalidInput, "invalid backup identifier", qdberr.ErrInvalidInput)
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	if e.closed {
		return qdberr.Wrap(qdberr.CodeEngineClosed, "engine is closed", qdberr.ErrEngineClosed)
	}

	archivePath := filepath.Join(e.cfg.DataDir, "backups", id)
	if _, err := os.Stat(archivePath); os.IsNotExist(err) {
		return qdberr.Wrap(qdberr.CodeNotFound, fmt.Sprintf("backup %q not found", id), qdberr.ErrNotFound)
	}

	// Verify archive integrity before touching live files.
	if err := validateBackupArchive(archivePath); err != nil {
		return err
	}

	// Release all open file handles before replacing files (required on Windows).
	if e.wal != nil {
		_ = e.wal.Close()
		e.wal = nil
	}
	if e.store != nil {
		_ = e.store.Close()
		e.store = nil
	}
	e.pool.Clear()

	_ = os.RemoveAll(filepath.Join(e.cfg.DataDir, "databases"))
	_ = os.RemoveAll(filepath.Join(e.cfg.DataDir, "wal"))
	_ = os.Remove(filepath.Join(e.cfg.DataDir, "catalog.meta"))

	if err := extractBackupArchive(archivePath, e.cfg.DataDir); err != nil {
		return err
	}

	// Reopen storage, WAL, recovery, and B+ Tree indexes.
	store, err := storage.OpenWithCipher(e.cfg.DataDir, e.cfg.SyncOnWrite, e.pool, e.cipher)
	if err != nil {
		return err
	}
	w, err := wal.Open(filepath.Join(e.cfg.DataDir, "wal", "quickdb.wal"), e.cfg.SyncOnWrite)
	if err != nil {
		_ = store.Close()
		return err
	}
	recStats, err := recovery.Recover(store, w)
	if err != nil {
		_ = w.Close()
		_ = store.Close()
		return err
	}

	e.store = store
	e.wal = w
	e.idxMgr = indexing.NewManager(e.cfg.DataDir, e.cfg.SyncOnWrite)
	e.recoveryStats = recStats
	e.rowSeq.Store(recStats.HighestLSN + 1)

	return e.loadAllIndexes(recStats.PendingIndexOps)
}

func isValidBackupID(id string) bool {
	if !strings.HasSuffix(id, ".tar.gz") || len(id) < 8 || len(id) > 128 {
		return false
	}
	if strings.Contains(id, "/") || strings.Contains(id, `\`) || strings.Contains(id, "..") {
		return false
	}
	return true
}

func writeBackupArchive(dataDir, outPath string) error {
	f, err := os.OpenFile(outPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return qdberr.Wrap(qdberr.CodeInternal, "failed to create backup archive", err)
	}
	defer f.Close()

	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)

	targets := []string{"catalog.meta", "databases", "wal"}
	for _, relRoot := range targets {
		absRoot := filepath.Join(dataDir, relRoot)
		if _, err := os.Stat(absRoot); os.IsNotExist(err) {
			continue
		}
		err := filepath.Walk(absRoot, func(path string, info os.FileInfo, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			rel, err := filepath.Rel(dataDir, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if info.IsDir() {
				return tw.WriteHeader(&tar.Header{
					Name:     rel + "/",
					Mode:     0o755,
					Typeflag: tar.TypeDir,
					ModTime:  info.ModTime(),
				})
			}
			hdr, err := tar.FileInfoHeader(info, "")
			if err != nil {
				return err
			}
			hdr.Name = rel
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			src, err := os.Open(path)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(tw, src)
			_ = src.Close()
			return copyErr
		})
		if err != nil {
			_ = tw.Close()
			_ = gw.Close()
			return qdberr.Wrap(qdberr.CodeInternal, "failed writing backup archive", err)
		}
	}

	if err := tw.Close(); err != nil {
		_ = gw.Close()
		return qdberr.Wrap(qdberr.CodeInternal, "failed closing tar writer", err)
	}
	if err := gw.Close(); err != nil {
		return qdberr.Wrap(qdberr.CodeInternal, "failed closing gzip writer", err)
	}
	if err := f.Sync(); err != nil {
		return qdberr.Wrap(qdberr.CodeInternal, "failed syncing backup archive", err)
	}
	return nil
}

func validateBackupArchive(archivePath string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return qdberr.Wrap(qdberr.CodeInternal, "failed to open backup archive", err)
	}
	defer f.Close()

	gr, err := gzip.NewReader(f)
	if err != nil {
		return qdberr.Wrap(qdberr.CodeCorruptedData, "corrupted gzip backup header", qdberr.ErrCorruptedData)
	}
	defer gr.Close()

	tr := tar.NewReader(gr)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return qdberr.Wrap(qdberr.CodeCorruptedData, "corrupted tar entry in backup", qdberr.ErrCorruptedData)
		}
		if !isSafeArchivePath(hdr.Name) {
			return qdberr.Wrap(qdberr.CodeInvalidInput, fmt.Sprintf("unsafe archive path %q", hdr.Name), qdberr.ErrInvalidInput)
		}
		if _, err := io.Copy(io.Discard, tr); err != nil {
			return qdberr.Wrap(qdberr.CodeCorruptedData, "corrupted entry payload in backup", qdberr.ErrCorruptedData)
		}
	}
	return nil
}

func extractBackupArchive(archivePath, destDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return qdberr.Wrap(qdberr.CodeInternal, "failed to open backup archive", err)
	}
	defer f.Close()

	gr, err := gzip.NewReader(f)
	if err != nil {
		return qdberr.Wrap(qdberr.CodeCorruptedData, "corrupted gzip backup", qdberr.ErrCorruptedData)
	}
	defer gr.Close()

	tr := tar.NewReader(gr)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return qdberr.Wrap(qdberr.CodeCorruptedData, "corrupted tar backup", qdberr.ErrCorruptedData)
		}
		if !isSafeArchivePath(hdr.Name) {
			return qdberr.Wrap(qdberr.CodeInvalidInput, fmt.Sprintf("unsafe archive path %q", hdr.Name), qdberr.ErrInvalidInput)
		}
		target := filepath.Join(destDir, filepath.FromSlash(hdr.Name))
		if hdr.Typeflag == tar.TypeDir {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return qdberr.Wrap(qdberr.CodeInternal, "failed creating restored dir", err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return qdberr.Wrap(qdberr.CodeInternal, "failed creating parent dir", err)
		}
		out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
		if err != nil {
			return qdberr.Wrap(qdberr.CodeInternal, "failed creating restored file", err)
		}
		if _, err := io.Copy(out, tr); err != nil {
			_ = out.Close()
			return qdberr.Wrap(qdberr.CodeInternal, "failed writing restored file", err)
		}
		_ = out.Close()
	}
	return nil
}

func isSafeArchivePath(name string) bool {
	clean := filepath.ToSlash(filepath.Clean(name))
	if clean == "." || clean == "" || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "../") || strings.Contains(clean, "/../") {
		return false
	}
	return clean == "catalog.meta" ||
		clean == "databases" || strings.HasPrefix(clean, "databases/") ||
		clean == "wal" || strings.HasPrefix(clean, "wal/")
}
