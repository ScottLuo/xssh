package clipboard

import (
	"fmt"
)

// Code is the stable, frontend-visible clipboard error code.
type Code string

const (
	CodeNoTool           Code = "no_tool"
	CodePermissionDenied Code = "permission_denied"
	CodeTimeout          Code = "timeout"
	CodeUnavailable      Code = "unavailable"
	CodeClosed           Code = "closed"
	CodeUnknown          Code = "unknown"
)

// Error describes a clipboard failure using the public error contract.
// Definite reports whether another adapter may be tried after this failure.
// Timeouts, cancellation, and unknown outcomes are deliberately not definite:
// in particular, a timed-out write may already have changed the clipboard.
type Error struct {
	Code     Code
	Detail   string
	Err      error
	Definite bool
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	detail := e.Detail
	if detail == "" && e.Err != nil {
		detail = e.Err.Error()
	}
	if detail == "" {
		detail = string(e.Code)
	}
	return fmt.Sprintf("clipboard: %s: %s", e.Code, detail)
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// Is lets callers use errors.Is with the sentinel values below.
func (e *Error) Is(target error) bool {
	other, ok := target.(*Error)
	return ok && e != nil && e.Code == other.Code
}

// Sentinel errors support errors.Is while preserving detailed errors at return sites.
var (
	ErrNoTool           = &Error{Code: CodeNoTool, Detail: "no suitable native clipboard tool is available"}
	ErrPermissionDenied = &Error{Code: CodePermissionDenied, Detail: "clipboard access was denied"}
	ErrTimeout          = &Error{Code: CodeTimeout, Detail: "clipboard operation exceeded its deadline"}
	ErrUnavailable      = &Error{Code: CodeUnavailable, Detail: "clipboard is unavailable"}
	ErrClosed           = &Error{Code: CodeClosed, Detail: "clipboard service is closed"}
	ErrUnknown          = &Error{Code: CodeUnknown, Detail: "native clipboard operation failed"}
)

// NewError creates an error suitable for adapters and tests. Unknown and
// timeout/closed errors are not retryable; other codes represent a definite
// failure that may allow the next adapter to run.
func NewError(code Code, detail string) error {
	definite := code != CodeTimeout && code != CodeClosed && code != CodeUnknown
	return &Error{Code: code, Detail: detail, Definite: definite}
}

func newError(code Code, detail string, definite bool, cause error) error {
	return &Error{Code: code, Detail: detail, Err: cause, Definite: definite}
}

func noToolError(cause error) error {
	return newError(CodeNoTool, "no suitable native clipboard tool is available", true, cause)
}

func timeoutError(cause error) error {
	return newError(CodeTimeout, "clipboard operation exceeded its deadline", false, cause)
}

func closedError(cause error) error {
	return newError(CodeClosed, "clipboard operation was canceled", false, cause)
}
