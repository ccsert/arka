package domain

import (
	"errors"
	"fmt"
	"net/http"
)

// ErrorCode is the canonical, exhaustive machine-readable error code catalog for Arka.
type ErrorCode string

const (
	ErrCodeInvalidInput      ErrorCode = "invalid_input"
	ErrCodeUnauthorized      ErrorCode = "unauthorized"
	ErrCodeQuarantined       ErrorCode = "quarantined"
	ErrCodeForbidden         ErrorCode = "forbidden"
	ErrCodeNotFound          ErrorCode = "not_found"
	ErrCodeConflict          ErrorCode = "conflict"
	ErrCodeUnsupportedFormat ErrorCode = "unsupported_format"
	ErrCodeChecksumMismatch  ErrorCode = "checksum_mismatch"
	ErrCodeUpstreamError     ErrorCode = "upstream_error"
	ErrCodeStorageError      ErrorCode = "storage_error"
	ErrCodeQuotaExceeded     ErrorCode = "quota_exceeded"
	ErrCodeInvalidState      ErrorCode = "invalid_state"
	ErrCodeInternal          ErrorCode = "internal_error"
)

// Error represents a structured domain error mapped deterministically to RFC 9457 Problem Details.
type Error struct {
	References    []string // Names of resources preventing the operation.
	LicensePolicy *LicenseDownloadFailure
	Code          ErrorCode
	Status        int
	Message       string
	Cause         error
}

func (e *Error) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("%s: %s (%v)", e.Code, e.Message, e.Cause)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func (e *Error) Unwrap() error { return e.Cause }

func InvalidInput(msg string) *Error {
	return &Error{Code: ErrCodeInvalidInput, Status: http.StatusBadRequest, Message: msg}
}

func Unauthorized(msg string) *Error {
	return &Error{Code: ErrCodeUnauthorized, Status: http.StatusUnauthorized, Message: msg}
}

func Forbidden(msg string) *Error {
	return &Error{Code: ErrCodeForbidden, Status: http.StatusForbidden, Message: msg}
}

func NotFound(msg string) *Error {
	return &Error{Code: ErrCodeNotFound, Status: http.StatusNotFound, Message: msg}
}

func Conflict(msg string) *Error {
	return &Error{Code: ErrCodeConflict, Status: http.StatusConflict, Message: msg}
}

func UnsupportedFormat(format string) *Error {
	return &Error{
		Code:    ErrCodeUnsupportedFormat,
		Status:  http.StatusBadRequest,
		Message: fmt.Sprintf("format %q is not registered", format),
	}
}

func ChecksumMismatch(msg string) *Error {
	return &Error{Code: ErrCodeChecksumMismatch, Status: http.StatusBadRequest, Message: msg}
}

func UpstreamError(msg string, cause error) *Error {
	return &Error{Code: ErrCodeUpstreamError, Status: http.StatusBadGateway, Message: msg, Cause: cause}
}

func StorageError(msg string, cause error) *Error {
	return &Error{Code: ErrCodeStorageError, Status: http.StatusServiceUnavailable, Message: msg, Cause: cause}
}

func QuotaExceeded(msg string) *Error {
	return &Error{Code: ErrCodeQuotaExceeded, Status: http.StatusInsufficientStorage, Message: msg}
}

func InvalidState(msg string) *Error {
	return &Error{Code: ErrCodeInvalidState, Status: http.StatusConflict, Message: msg}
}

func Internal(msg string, cause error) *Error {
	return &Error{Code: ErrCodeInternal, Status: http.StatusInternalServerError, Message: msg, Cause: cause}
}

func AsError(err error) (*Error, bool) {
	var target *Error
	if errors.As(err, &target) {
		return target, true
	}
	return nil, false
}

func IsCode(err error, code ErrorCode) bool {
	if de, ok := AsError(err); ok {
		return de.Code == code
	}
	return false
}

func Quarantined(msg string) error {
	return &Error{Code: ErrCodeQuarantined, Status: http.StatusForbidden, Message: msg}
}
