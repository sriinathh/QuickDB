package wal

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	sonaerr "github.com/sonadb/sona-db/pkg/errors"
)

const (
	walMagic      = "SWAL"
	walVersionV1  = uint32(1)
	walVersion    = uint32(2)
	walHeaderSize = 12 // 4B magic + 4B version + 4B reserved
	// frameHeaderSizeV1: 4B CRC + 8B LSN + 8B Timestamp + 1B OpType + 2B DbLen + 2B TableLen + 4B KeyLen + 4B ValLen
	frameHeaderSizeV1 = 33
	// frameHeaderSizeV2 adds 8B TxnID right after OpType.
	frameHeaderSizeV2 = 41
)

// OpType identifies the operation recorded in a WAL entry.
type OpType uint8

const (
	OpCreateDatabase OpType = 1
	OpDropDatabase   OpType = 2
	OpCreateTable    OpType = 3
	OpDropTable      OpType = 4
	OpPut            OpType = 5
	OpDelete         OpType = 6
	OpCheckpoint     OpType = 7
	OpCreateIndex    OpType = 8
	OpDropIndex      OpType = 9
	OpTxnBegin       OpType = 10
	OpTxnCommit      OpType = 11
	OpTxnAbort       OpType = 12
)

func (op OpType) String() string {
	switch op {
	case OpCreateDatabase:
		return "CREATE_DATABASE"
	case OpDropDatabase:
		return "DROP_DATABASE"
	case OpCreateTable:
		return "CREATE_TABLE"
	case OpDropTable:
		return "DROP_TABLE"
	case OpPut:
		return "PUT"
	case OpDelete:
		return "DELETE"
	case OpCheckpoint:
		return "CHECKPOINT"
	case OpCreateIndex:
		return "CREATE_INDEX"
	case OpDropIndex:
		return "DROP_INDEX"
	case OpTxnBegin:
		return "TXN_BEGIN"
	case OpTxnCommit:
		return "TXN_COMMIT"
	case OpTxnAbort:
		return "TXN_ABORT"
	default:
		return fmt.Sprintf("UNKNOWN(%d)", op)
	}
}

// Entry represents a single Write-Ahead Log record.
type Entry struct {
	LSN       uint64
	Timestamp int64
	Op        OpType
	TxnID     uint64
	Database  string
	Table     string
	Key       string
	Value     []byte
}

// WAL manages an append-only, checksummed Write-Ahead Log on disk.
type WAL struct {
	mu          sync.Mutex
	path        string
	file        *os.File
	version     uint32
	syncOnWrite bool
	lastLSN     uint64
	closed      bool
}

// Open opens or creates the WAL file at path, validates its header,
// and truncates any incomplete trailing frame left by an interrupted write.
func Open(path string, syncOnWrite bool) (*WAL, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, sonaerr.Wrap(sonaerr.CodeInternal, "failed to create WAL directory", err)
	}

	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, sonaerr.Wrap(sonaerr.CodeInternal, "failed to open WAL file", err)
	}

	w := &WAL{
		path:        path,
		file:        f,
		version:     walVersion,
		syncOnWrite: syncOnWrite,
	}

	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, sonaerr.Wrap(sonaerr.CodeInternal, "failed to stat WAL file", err)
	}

	if info.Size() == 0 {
		if err := w.writeHeader(); err != nil {
			_ = f.Close()
			return nil, err
		}
		return w, nil
	}

	if err := w.validateAndScan(); err != nil {
		_ = f.Close()
		return nil, err
	}

	return w, nil
}

func (w *WAL) writeHeader() error {
	var hdr [walHeaderSize]byte
	copy(hdr[0:4], walMagic)
	binary.LittleEndian.PutUint32(hdr[4:8], w.version)
	binary.LittleEndian.PutUint32(hdr[8:12], 0)

	if _, err := w.file.Seek(0, io.SeekStart); err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to seek WAL header", err)
	}
	if _, err := w.file.Write(hdr[:]); err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to write WAL header", err)
	}
	if w.syncOnWrite {
		if err := w.file.Sync(); err != nil {
			return sonaerr.Wrap(sonaerr.CodeInternal, "failed to sync WAL header", err)
		}
	}
	return nil
}

func (w *WAL) validateAndScan() error {
	if _, err := w.file.Seek(0, io.SeekStart); err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to seek WAL start", err)
	}

	var hdr [walHeaderSize]byte
	if _, err := io.ReadFull(w.file, hdr[:]); err != nil {
		return sonaerr.Wrap(sonaerr.CodeCorruptedData, "WAL header is missing or truncated", sonaerr.ErrCorruptedData)
	}
	if string(hdr[0:4]) != walMagic {
		return sonaerr.Wrap(sonaerr.CodeCorruptedData, "invalid WAL magic header", sonaerr.ErrCorruptedData)
	}
	ver := binary.LittleEndian.Uint32(hdr[4:8])
	if ver != walVersionV1 && ver != walVersion {
		return sonaerr.Wrap(sonaerr.CodeCorruptedData, fmt.Sprintf("unsupported WAL version %d", ver), sonaerr.ErrCorruptedData)
	}
	w.version = ver

	validEnd := int64(walHeaderSize)
	for {
		entry, nextOffset, torn, err := readNextFrame(w.file, validEnd, w.version)
		if err != nil {
			return err
		}
		if torn {
			if err := w.file.Truncate(validEnd); err != nil {
				return sonaerr.Wrap(sonaerr.CodeInternal, "failed to truncate torn WAL tail", err)
			}
			break
		}
		if entry == nil {
			break
		}
		if entry.LSN > w.lastLSN {
			w.lastLSN = entry.LSN
		}
		validEnd = nextOffset
	}

	if _, err := w.file.Seek(validEnd, io.SeekStart); err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to position WAL append cursor", err)
	}
	return nil
}

// Append writes a single entry to the WAL and syncs if configured.
func (w *WAL) Append(entry Entry) (uint64, error) {
	lsns, err := w.AppendBatch([]Entry{entry})
	if err != nil {
		return 0, err
	}
	return lsns[0], nil
}

// AppendBatch atomically writes multiple entries to the WAL with a single fsync.
func (w *WAL) AppendBatch(entries []Entry) ([]uint64, error) {
	if len(entries) == 0 {
		return nil, nil
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return nil, sonaerr.Wrap(sonaerr.CodeEngineClosed, "WAL is closed", sonaerr.ErrEngineClosed)
	}

	lsns := make([]uint64, len(entries))
	var totalBytes []byte
	for i, entry := range entries {
		if len(entry.Database) > 65535 || len(entry.Table) > 65535 {
			return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, "database or table name exceeds WAL frame limit", sonaerr.ErrInvalidInput)
		}
		if entry.LSN == 0 {
			w.lastLSN++
			entry.LSN = w.lastLSN
		} else if entry.LSN > w.lastLSN {
			w.lastLSN = entry.LSN
		}
		if entry.Timestamp == 0 {
			entry.Timestamp = time.Now().UTC().UnixNano()
		}
		lsns[i] = entry.LSN
		frame := encodeFrame(entry, w.version)
		totalBytes = append(totalBytes, frame...)
	}

	if _, err := w.file.Seek(0, io.SeekEnd); err != nil {
		return nil, sonaerr.Wrap(sonaerr.CodeInternal, "failed to seek WAL end", err)
	}
	if _, err := w.file.Write(totalBytes); err != nil {
		return nil, sonaerr.Wrap(sonaerr.CodeInternal, "failed to append WAL frame batch", err)
	}
	if w.syncOnWrite {
		if err := w.file.Sync(); err != nil {
			return nil, sonaerr.Wrap(sonaerr.CodeInternal, "failed to sync WAL", err)
		}
	}
	return lsns, nil
}

// ReadAll reads and checksum-verifies every WAL entry from the beginning of the log.
func (w *WAL) ReadAll() ([]Entry, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return nil, sonaerr.Wrap(sonaerr.CodeEngineClosed, "WAL is closed", sonaerr.ErrEngineClosed)
	}

	offset := int64(walHeaderSize)
	var entries []Entry
	for {
		entry, nextOffset, torn, err := readNextFrame(w.file, offset, w.version)
		if err != nil {
			return nil, err
		}
		if torn || entry == nil {
			break
		}
		entries = append(entries, *entry)
		offset = nextOffset
	}

	if _, err := w.file.Seek(0, io.SeekEnd); err != nil {
		return nil, sonaerr.Wrap(sonaerr.CodeInternal, "failed to restore WAL cursor", err)
	}
	return entries, nil
}

// Reset truncates the WAL back to its header after a full checkpoint while preserving lastLSN.
func (w *WAL) Reset(minLSN uint64) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return sonaerr.Wrap(sonaerr.CodeEngineClosed, "WAL is closed", sonaerr.ErrEngineClosed)
	}

	if minLSN > w.lastLSN {
		w.lastLSN = minLSN
	}

	w.version = walVersion
	if err := w.file.Truncate(0); err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to truncate WAL during reset", err)
	}
	if err := w.writeHeader(); err != nil {
		return err
	}
	if _, err := w.file.Seek(walHeaderSize, io.SeekStart); err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to seek WAL after reset", err)
	}
	return nil
}

// Sync flushes buffered OS writes for the WAL to persistent storage.
func (w *WAL) Sync() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return sonaerr.Wrap(sonaerr.CodeEngineClosed, "WAL is closed", sonaerr.ErrEngineClosed)
	}
	return w.file.Sync()
}

// LastLSN returns the highest LSN seen or generated by this WAL.
func (w *WAL) LastLSN() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.lastLSN
}

// SetMinLSN raises the WAL's LSN counter when recovery finds higher LSNs in data files.
func (w *WAL) SetMinLSN(lsn uint64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if lsn > w.lastLSN {
		w.lastLSN = lsn
	}
}

// Close flushes and closes the WAL file handle.
func (w *WAL) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return nil
	}
	w.closed = true
	if err := w.file.Sync(); err != nil {
		_ = w.file.Close()
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to sync WAL on close", err)
	}
	if err := w.file.Close(); err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to close WAL file", err)
	}
	return nil
}

func encodeFrame(entry Entry, ver uint32) []byte {
	dbBytes := []byte(entry.Database)
	tblBytes := []byte(entry.Table)
	keyBytes := []byte(entry.Key)
	valBytes := entry.Value

	hdrSize := frameHeaderSizeV2
	if ver == walVersionV1 {
		hdrSize = frameHeaderSizeV1
	}

	totalLen := hdrSize + len(dbBytes) + len(tblBytes) + len(keyBytes) + len(valBytes)
	buf := make([]byte, totalLen)

	binary.LittleEndian.PutUint64(buf[4:12], entry.LSN)
	binary.LittleEndian.PutUint64(buf[12:20], uint64(entry.Timestamp))
	buf[20] = byte(entry.Op)

	if ver == walVersionV1 {
		binary.LittleEndian.PutUint16(buf[21:23], uint16(len(dbBytes)))
		binary.LittleEndian.PutUint16(buf[23:25], uint16(len(tblBytes)))
		binary.LittleEndian.PutUint32(buf[25:29], uint32(len(keyBytes)))
		binary.LittleEndian.PutUint32(buf[29:33], uint32(len(valBytes)))
	} else {
		binary.LittleEndian.PutUint64(buf[21:29], entry.TxnID)
		binary.LittleEndian.PutUint16(buf[29:31], uint16(len(dbBytes)))
		binary.LittleEndian.PutUint16(buf[31:33], uint16(len(tblBytes)))
		binary.LittleEndian.PutUint32(buf[33:37], uint32(len(keyBytes)))
		binary.LittleEndian.PutUint32(buf[37:41], uint32(len(valBytes)))
	}

	pos := hdrSize
	copy(buf[pos:], dbBytes)
	pos += len(dbBytes)
	copy(buf[pos:], tblBytes)
	pos += len(tblBytes)
	copy(buf[pos:], keyBytes)
	pos += len(keyBytes)
	copy(buf[pos:], valBytes)

	checksum := crc32.ChecksumIEEE(buf[4:])
	binary.LittleEndian.PutUint32(buf[0:4], checksum)
	return buf
}

func readNextFrame(f *os.File, offset int64, ver uint32) (*Entry, int64, bool, error) {
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, offset, false, sonaerr.Wrap(sonaerr.CodeInternal, "failed to seek WAL frame", err)
	}

	hdrSize := frameHeaderSizeV2
	if ver == walVersionV1 {
		hdrSize = frameHeaderSizeV1
	}

	hdr := make([]byte, hdrSize)
	n, err := io.ReadFull(f, hdr)
	if err == io.EOF && n == 0 {
		return nil, offset, false, nil
	}
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return nil, offset, true, nil
	}
	if err != nil {
		return nil, offset, false, sonaerr.Wrap(sonaerr.CodeInternal, "failed to read WAL frame header", err)
	}

	expectedCRC := binary.LittleEndian.Uint32(hdr[0:4])
	lsn := binary.LittleEndian.Uint64(hdr[4:12])
	ts := int64(binary.LittleEndian.Uint64(hdr[12:20]))
	op := OpType(hdr[20])

	var txnID uint64
	var dbLen, tblLen, keyLen, valLen int
	if ver == walVersionV1 {
		dbLen = int(binary.LittleEndian.Uint16(hdr[21:23]))
		tblLen = int(binary.LittleEndian.Uint16(hdr[23:25]))
		keyLen = int(binary.LittleEndian.Uint32(hdr[25:29]))
		valLen = int(binary.LittleEndian.Uint32(hdr[29:33]))
	} else {
		txnID = binary.LittleEndian.Uint64(hdr[21:29])
		dbLen = int(binary.LittleEndian.Uint16(hdr[29:31]))
		tblLen = int(binary.LittleEndian.Uint16(hdr[31:33]))
		keyLen = int(binary.LittleEndian.Uint32(hdr[33:37]))
		valLen = int(binary.LittleEndian.Uint32(hdr[37:41]))
	}

	payloadLen := dbLen + tblLen + keyLen + valLen
	payload := make([]byte, payloadLen)
	if _, err := io.ReadFull(f, payload); err != nil {
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return nil, offset, true, nil
		}
		return nil, offset, false, sonaerr.Wrap(sonaerr.CodeInternal, "failed to read WAL frame payload", err)
	}

	h := crc32.NewIEEE()
	_, _ = h.Write(hdr[4:])
	_, _ = h.Write(payload)
	if h.Sum32() != expectedCRC {
		return nil, offset, false, sonaerr.Wrap(
			sonaerr.CodeCorruptedData,
			fmt.Sprintf("WAL checksum mismatch at offset %d (LSN %d)", offset, lsn),
			sonaerr.ErrCorruptedData,
		)
	}

	pos := 0
	db := string(payload[pos : pos+dbLen])
	pos += dbLen
	tbl := string(payload[pos : pos+tblLen])
	pos += tblLen
	key := string(payload[pos : pos+keyLen])
	pos += keyLen
	val := make([]byte, valLen)
	copy(val, payload[pos:pos+valLen])

	nextOffset := offset + int64(hdrSize) + int64(payloadLen)
	return &Entry{
		LSN:       lsn,
		Timestamp: ts,
		Op:        op,
		TxnID:     txnID,
		Database:  db,
		Table:     tbl,
		Key:       key,
		Value:     val,
	}, nextOffset, false, nil
}
