package errors

import (
	"errors"
	"fmt"
)

// Code identifies a machine-readable SONA DB error category.
type Code string

const (
	CodeNotFound      Code = "NOT_FOUND"
	CodeAlreadyExists Code = "ALREADY_EXISTS"
	CodeInvalidInput  Code = "INVALID_INPUT"
	CodeCorruptedData Code = "CORRUPTED_DATA"
	CodeEngineClosed  Code = "ENGINE_CLOSED"
	CodeUnauthorized  Code = "UNAUTHORIZED"
	CodeForbidden     Code = "FORBIDDEN"
	CodeRateLimited   Code = "RATE_LIMITED"
	CodeQuotaExceeded Code = "QUOTA_EXCEEDED"
	CodeReadOnly      Code = "READ_ONLY_REPLICA"
	CodeDeadlock      Code = "DEADLOCK"
	CodeTxnClosed     Code = "TXN_CLOSED"
	CodeInternal      Code = "INTERNAL_ERROR"
)

var (
	ErrNotFound         = errors.New("not found")
	ErrAlreadyExists    = errors.New("already exists")
	ErrInvalidInput     = errors.New("invalid input")
	ErrCorruptedData    = errors.New("corrupted data")
	ErrEngineClosed     = errors.New("engine is closed")
	ErrUnauthorized     = errors.New("unauthorized")
	ErrForbidden        = errors.New("forbidden")
	ErrRateLimited      = errors.New("rate limited")
	ErrQuotaExceeded    = errors.New("quota exceeded")
	ErrReadOnlyReplica  = errors.New("replica node is read-only")
	ErrDeadlock         = errors.New("deadlock detected")
	ErrTxnClosed        = errors.New("transaction is already closed")
	ErrDatabaseExists   = fmt.Errorf("database %w", ErrAlreadyExists)
	ErrDatabaseNotFound = fmt.Errorf("database %w", ErrNotFound)
	ErrTableExists      = fmt.Errorf("table %w", ErrAlreadyExists)
	ErrTableNotFound    = fmt.Errorf("table %w", ErrNotFound)
	ErrKeyExists        = fmt.Errorf("record key %w", ErrAlreadyExists)
	ErrKeyNotFound      = fmt.Errorf("record key %w", ErrNotFound)
)

// SonaError represents a structured domain error with an error code and optional cause.
type SonaError struct {
	Code    Code
	Message string
	Cause   error
}

func (e *SonaError) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.Cause)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func (e *SonaError) Unwrap() error {
	return e.Cause
}

// New creates a SonaError without an underlying cause.
func New(code Code, message string) *SonaError {
	return &SonaError{
		Code:    code,
		Message: message,
	}
}

// Wrap creates a SonaError wrapping an existing cause error.
func Wrap(code Code, message string, cause error) *SonaError {
	return &SonaError{
		Code:    code,
		Message: message,
		Cause:   cause,
	}
}

// CodeOf extracts the Code from an error chain, returning CodeInternal if none is found.
func CodeOf(err error) Code {
	if err == nil {
		return ""
	}
	var se *SonaError
	if errors.As(err, &se) {
		return se.Code
	}
	switch {
	case errors.Is(err, ErrNotFound):
		return CodeNotFound
	case errors.Is(err, ErrAlreadyExists):
		return CodeAlreadyExists
	case errors.Is(err, ErrInvalidInput):
		return CodeInvalidInput
	case errors.Is(err, ErrCorruptedData):
		return CodeCorruptedData
	case errors.Is(err, ErrEngineClosed):
		return CodeEngineClosed
	case errors.Is(err, ErrUnauthorized):
		return CodeUnauthorized
	case errors.Is(err, ErrForbidden):
		return CodeForbidden
	case errors.Is(err, ErrRateLimited):
		return CodeRateLimited
	case errors.Is(err, ErrQuotaExceeded):
		return CodeQuotaExceeded
	case errors.Is(err, ErrReadOnlyReplica):
		return CodeReadOnly
	case errors.Is(err, ErrDeadlock):
		return CodeDeadlock
	case errors.Is(err, ErrTxnClosed):
		return CodeTxnClosed
	default:
		return CodeInternal
	}
}

// Is re-exports standard errors.Is for callers using this package.
func Is(err, target error) bool {
	return errors.Is(err, target)
}
