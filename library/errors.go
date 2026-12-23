package library

import (
	"errors"
)

// ErrorCode is a stable machine-readable failure code returned to callers and
// mapped by the web layer to HTTP/UI responses.
type ErrorCode string

const (
	CodePhraseMismatch     ErrorCode = "phrase_mismatch"
	CodePlanMissing        ErrorCode = "plan_missing"
	CodePlanExpired        ErrorCode = "plan_expired"
	CodePlanUsed           ErrorCode = "plan_used"
	CodeScanRunning        ErrorCode = "scan_running"
	CodeGroupChanged       ErrorCode = "group_changed"
	CodeFileMissing        ErrorCode = "file_missing"
	CodeFileChanged        ErrorCode = "file_changed"
	CodeFingerprintChanged ErrorCode = "fingerprint_changed"
	CodeIOError            ErrorCode = "io_error"
	CodeInvalidKeeper      ErrorCode = "invalid_keeper"
	CodeGroupNotFound      ErrorCode = "group_not_found"
	CodeNoEligible         ErrorCode = "no_eligible"
	CodeRemovalNotAllowed  ErrorCode = "removal_not_allowed"
	CodeLibraryNotFound    ErrorCode = "library_not_found"
	CodeLibraryError       ErrorCode = "library_error"
	CodeInvalidRoot        ErrorCode = "invalid_root"
	CodeTrackNotFound      ErrorCode = "track_not_found"
	CodeDatabase           ErrorCode = "database_error"
	CodePathSafety         ErrorCode = "path_safety"
	CodeTrash              ErrorCode = "trash_error"
	CodeRestore            ErrorCode = "restore_error"
	CodeRestoreConflict    ErrorCode = "restore_conflict"
)

// Error is the typed Wave Twin domain error. Err preserves an underlying error
// for errors.Is/errors.As; Conflicts and RollbackErrors carry restore/rollback
// diagnostics for the UI.
type Error struct {
	Code           ErrorCode
	Message        string
	Conflicts      []string
	ExistingPaths  []string
	RollbackErrors []string
	Missing        []string
	Err            error
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func newError(code ErrorCode, message string) *Error {
	return &Error{Code: code, Message: message}
}

func wrapError(code ErrorCode, message string, err error) *Error {
	return &Error{Code: code, Message: message, Err: err}
}

// CodeOf returns the typed Wave Twin error code, or "" for other errors.
func CodeOf(err error) ErrorCode {
	if err == nil {
		return ""
	}
	var domain *Error
	if errors.As(err, &domain) {
		return domain.Code
	}
	return ""
}

// IsCode reports whether err is a typed error with the given code.
func IsCode(err error, code ErrorCode) bool {
	return CodeOf(err) == code
}

// ConflictsOf returns restore conflict paths/messages attached to err.
func ConflictsOf(err error) []string {
	var domain *Error
	if errors.As(err, &domain) && domain != nil {
		out := make([]string, len(domain.Conflicts))
		copy(out, domain.Conflicts)
		return out
	}
	return nil
}

// ExistingPathsOf returns bare restore destination paths that already exist.
func ExistingPathsOf(err error) []string {
	var domain *Error
	if errors.As(err, &domain) && domain != nil {
		out := make([]string, len(domain.ExistingPaths))
		copy(out, domain.ExistingPaths)
		return out
	}
	return nil
}

// RollbackErrorsOf returns rollback error details attached to err.
func RollbackErrorsOf(err error) []string {
	var domain *Error
	if errors.As(err, &domain) && domain != nil {
		out := make([]string, len(domain.RollbackErrors))
		copy(out, domain.RollbackErrors)
		return out
	}
	return nil
}

func libraryError(message string) *Error {
	return newError(CodeLibraryError, message)
}

func scanInProgressError(message string) *Error {
	return newError(CodeScanRunning, message)
}

func confirmRejected(code ErrorCode, message string) *Error {
	return newError(code, message)
}

func restoreError(message string) *Error {
	return newError(CodeRestore, message)
}

func restoreConflictError(message string, conflicts []string) *Error {
	return &Error{Code: CodeRestoreConflict, Message: message, Conflicts: conflicts}
}

func restoreConflictDetailsError(message string, conflicts []string, existingPaths []string) *Error {
	return &Error{Code: CodeRestoreConflict, Message: message, Conflicts: conflicts, ExistingPaths: existingPaths}
}

func restoreExistingPathConflictError(message string, existingPaths ...string) *Error {
	return restoreConflictDetailsError(message, append([]string(nil), existingPaths...), append([]string(nil), existingPaths...))
}

func trashError(message string, rollbackErrors ...string) *Error {
	return &Error{Code: CodeTrash, Message: message, RollbackErrors: rollbackErrors}
}

func databaseError(message string, err error) *Error {
	return wrapError(CodeDatabase, message, err)
}

func pathSafetyError(message string) *Error {
	return newError(CodePathSafety, message)
}

func fileMissingError(message string) *Error {
	return newError(CodeFileMissing, message)
}

func fileChangedError(message string) *Error {
	return newError(CodeFileChanged, message)
}

// errorMessage returns the display message of any error.
func errorMessage(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// multiline helper used by rollback error aggregation.
func joinSemicolon(items []string) string {
	out := ""
	for i, item := range items {
		if i > 0 {
			out += "; "
		}
		out += item
	}
	return out
}

// formatState renders a manifest state like Python's repr for warnings.
func formatState(state string) string {
	return "'" + state + "'"
}
