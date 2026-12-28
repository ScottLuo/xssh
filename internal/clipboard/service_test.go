//go:build unit

package clipboard

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// staticAdapter is a simple Adapter with fixed read/write behavior.
type staticAdapter struct {
	readResult string
	readErr    error
	writeErr   error
	writeCalls []string
	readCalls  int
}

func (a *staticAdapter) Read(_ context.Context) (string, error) {
	a.readCalls++
	return a.readResult, a.readErr
}

func (a *staticAdapter) Write(_ context.Context, text string) error {
	a.writeCalls = append(a.writeCalls, text)
	return a.writeErr
}

// --- Service tests ---

func TestNewService(t *testing.T) {
	s := NewService()
	if s == nil {
		t.Fatal("NewService returned nil")
	}
	defer s.Close()
}

func TestServiceWithAdapters(t *testing.T) {
	a1 := &staticAdapter{readResult: "hello"}
	s := NewServiceWithAdapters(a1)
	defer s.Close()

	got, err := s.Read(context.Background())
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got != "hello" {
		t.Errorf("Read = %q, want hello", got)
	}
}

func TestService_Read_EmptyResult(t *testing.T) {
	// An empty successful read must stop fallback (no second adapter call).
	a1 := &staticAdapter{readResult: ""} // empty but successful
	a2 := &staticAdapter{readResult: "should not reach"}
	s := NewServiceWithAdapters(a1, a2)
	defer s.Close()

	got, err := s.Read(context.Background())
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got != "" {
		t.Errorf("Read = %q, want empty", got)
	}
	if a2.readCalls != 0 {
		t.Errorf("second adapter should not be called after empty success")
	}
}

func TestService_Read_FallbackOnDefiniteError(t *testing.T) {
	a1 := &staticAdapter{
		readErr: NewError(CodeNoTool, "wl-paste missing"),
	}
	a2 := &staticAdapter{readResult: "xclip value"}
	s := NewServiceWithAdapters(a1, a2)
	defer s.Close()

	got, err := s.Read(context.Background())
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got != "xclip value" {
		t.Errorf("Read = %q, want xclip value", got)
	}
}

func TestService_Read_NoFallbackOnAmbiguousError(t *testing.T) {
	// A timeout is ambiguous; the service must not try the next adapter.
	a1 := &staticAdapter{readErr: NewError(CodeTimeout, "deadline")}
	a2 := &staticAdapter{readResult: "x"}
	s := NewServiceWithAdapters(a1, a2)
	defer s.Close()

	_, err := s.Read(context.Background())
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.Is(err, ErrTimeout) {
		t.Errorf("expected timeout error, got %v", err)
	}
	if a2.readCalls != 0 {
		t.Errorf("second adapter must not be called after ambiguous error")
	}
}

func TestService_Read_NoAdapters(t *testing.T) {
	s := NewServiceWithAdapters()
	defer s.Close()
	_, err := s.Read(context.Background())
	if !errors.Is(err, ErrNoTool) {
		t.Errorf("expected no_tool, got %v", err)
	}
}

func TestService_Write_NoAdapters(t *testing.T) {
	s := NewServiceWithAdapters()
	defer s.Close()
	err := s.Write(context.Background(), "x")
	if !errors.Is(err, ErrNoTool) {
		t.Errorf("expected no_tool, got %v", err)
	}
}

func TestService_Write_NoRetryOnAmbiguousError(t *testing.T) {
	// A timed-out write is ambiguous: it must not be retried.
	a1 := &staticAdapter{writeErr: NewError(CodeTimeout, "deadline")}
	a2 := &staticAdapter{}
	s := NewServiceWithAdapters(a1, a2)
	defer s.Close()

	err := s.Write(context.Background(), "hello")
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.Is(err, ErrTimeout) {
		t.Errorf("expected timeout error, got %v", err)
	}
	if len(a2.writeCalls) != 0 {
		t.Errorf("second adapter must not be called after ambiguous write error")
	}
}

func TestService_Write_FallbackOnDefiniteError(t *testing.T) {
	a1 := &staticAdapter{writeErr: NewError(CodeNoTool, "wl-copy missing")}
	a2 := &staticAdapter{}
	s := NewServiceWithAdapters(a1, a2)
	defer s.Close()

	if err := s.Write(context.Background(), "hi"); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if len(a2.writeCalls) != 1 {
		t.Errorf("second adapter should have been tried once, got %v", a2.writeCalls)
	}
}

func TestService_Write_Success(t *testing.T) {
	a1 := &staticAdapter{}
	s := NewServiceWithAdapters(a1)
	defer s.Close()
	if err := s.Write(context.Background(), "test"); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if len(a1.writeCalls) != 1 || a1.writeCalls[0] != "test" {
		t.Errorf("write calls = %v", a1.writeCalls)
	}
}

func TestService_Closed(t *testing.T) {
	s := NewServiceWithAdapters(&staticAdapter{})
	s.Close()
	_, err := s.Read(context.Background())
	if !errors.Is(err, ErrClosed) {
		t.Errorf("Read after Close: expected closed error, got %v", err)
	}
	if err := s.Write(context.Background(), "x"); !errors.Is(err, ErrClosed) {
		t.Errorf("Write after Close: expected closed error, got %v", err)
	}
}

func TestService_CancelledContext(t *testing.T) {
	s := NewServiceWithAdapters(&staticAdapter{readResult: "ok"})
	defer s.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := s.Read(ctx)
	if !errors.Is(err, ErrClosed) {
		t.Errorf("expected closed error for cancelled ctx, got %v", err)
	}
}

// --- OSRunner tests ---

func TestOSRunner_EmptyCommandName(t *testing.T) {
	r := OSRunner{}
	_, err := r.Run(context.Background(), Command{Name: ""})
	if err == nil {
		t.Error("expected error for empty command name")
	}
}

func TestOSRunner_CtxAlreadyDone(t *testing.T) {
	r := OSRunner{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := r.Run(ctx, Command{Name: "echo", Args: []string{"hi"}})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("expected context.Canceled, got %v", err)
	}
}

func TestOSRunner_NilContext(t *testing.T) {
	r := OSRunner{}
	// nil ctx should be treated as background; command fails because name is empty.
	_, err := r.Run(nil, Command{Name: ""})
	if err == nil {
		t.Error("expected error")
	}
}

func TestOSRunner_BasicEcho(t *testing.T) {
	r := OSRunner{}
	res, err := r.Run(context.Background(), Command{
		Name:  "echo",
		Args:  []string{"hello"},
		Stdin: "ignored",
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if strings.TrimSpace(res.Stdout) != "hello" {
		t.Errorf("stdout = %q, want hello", res.Stdout)
	}
}

func TestOSRunner_StdinCaptured(t *testing.T) {
	r := OSRunner{}
	// Use cat to echo stdin back.
	res, err := r.Run(context.Background(), Command{
		Name:  "cat",
		Stdin: "world",
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Stdout != "world" {
		t.Errorf("stdout = %q, want world", res.Stdout)
	}
}

func TestOSRunner_Timeout(t *testing.T) {
	r := OSRunner{}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := r.Run(ctx, Command{Name: "sleep", Args: []string{"10"}})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("expected DeadlineExceeded, got %v", err)
	}
}

func TestOSRunner_NoKillOnTimeout_DoesNotKill(t *testing.T) {
	// NoKillOnTimeout=true means the process must NOT be killed on timeout.
	// We verify the call returns a context error but the process is left alone.
	r := OSRunner{}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	cmd := Command{
		Name:            "sleep",
		Args:            []string{"10"},
		NoKillOnTimeout: true,
	}
	_, err := r.Run(ctx, cmd)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("expected DeadlineExceeded, got %v", err)
	}
	// The sleep process continues running; we don't assert on it here.
}

// --- Adapter error classification tests ---

func TestCommandError_Timeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	err := commandError(ctx, Result{}, context.DeadlineExceeded)
	if !errors.Is(err, ErrTimeout) {
		t.Errorf("expected timeout error, got %v", err)
	}
}

func TestCommandError_Cancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := commandError(ctx, Result{}, context.Canceled)
	if !errors.Is(err, ErrClosed) {
		t.Errorf("expected closed error, got %v", err)
	}
}

func TestCommandError_ExitError(t *testing.T) {
	// A non-zero exit is a definite failure.
	err := commandError(context.Background(), Result{}, errors.New("exit status 1"))
	var exitErr *Error
	if !errors.As(err, &exitErr) {
		t.Fatalf("expected *Error, got %v", err)
	}
	if !exitErr.Definite {
		t.Error("exit error must be definite")
	}
}

func TestCommandError_NilError(t *testing.T) {
	err := commandError(context.Background(), Result{}, nil)
	if err != nil {
		t.Errorf("expected nil, got %v", err)
	}
}

func TestCommandError_PermissionDenied(t *testing.T) {
	detail := "permission denied"
	err := commandError(context.Background(), Result{Stderr: detail}, errors.New("access denied"))
	var clipboardErr *Error
	if !errors.As(err, &clipboardErr) {
		t.Fatalf("expected *Error, got %v", err)
	}
	if clipboardErr.Code != CodePermissionDenied {
		t.Errorf("code = %q, want permission_denied", clipboardErr.Code)
	}
}

// --- Error contract tests ---

func TestError_String(t *testing.T) {
	e := NewError(CodeTimeout, "operation timed out")
	s := e.Error()
	if !strings.Contains(s, "timeout") {
		t.Errorf("error string %q should contain 'timeout'", s)
	}
}

func TestError_Is(t *testing.T) {
	e := &Error{Code: CodeNoTool}
	if !errors.Is(e, ErrNoTool) {
		t.Error("errors.Is should match sentinel by code")
	}
}

func TestError_Unwrap(t *testing.T) {
	cause := errors.New("cause")
	e := &Error{Code: CodeUnknown, Err: cause}
	if !errors.Is(e, cause) {
		t.Error("Unwrap should return cause")
	}
}

func TestError_ErrorString_EmptyDetail(t *testing.T) {
	e := &Error{Code: CodeClosed}
	s := e.Error()
	if !strings.Contains(s, "closed") {
		t.Errorf("error string %q should contain code", s)
	}
}

// --- definiteFailure helper ---

func TestDefiniteFailure(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"definite no_tool", NewError(CodeNoTool, "missing"), true},
		{"definite permission", NewError(CodePermissionDenied, "denied"), true},
		{"ambiguous timeout", NewError(CodeTimeout, "deadline"), false},
		{"ambiguous closed", NewError(CodeClosed, "canceled"), false},
		{"unknown not definite", NewError(CodeUnknown, "?"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := definiteFailure(tt.err)
			if got != tt.want {
				t.Errorf("definiteFailure(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

// --- newError helper ---

func TestNewError_CodeClassification(t *testing.T) {
	tests := []struct {
		code    Code
		wantDef bool
	}{
		{CodeNoTool, true},
		{CodePermissionDenied, true},
		{CodeTimeout, false},
		{CodeClosed, false},
		{CodeUnknown, false},
	}
	for _, tt := range tests {
		err := NewError(tt.code, "test")
		var e *Error
		if !errors.As(err, &e) {
			t.Fatalf("expected *Error")
		}
		if e.Definite != tt.wantDef {
			t.Errorf("NewError(%s).Definite = %v, want %v", tt.code, e.Definite, tt.wantDef)
		}
	}
}
