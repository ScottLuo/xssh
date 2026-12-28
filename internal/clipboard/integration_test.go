//go:build integration

// Package clipboard integration tests. These tests execute real native
// processes (shell scripts standing in for clipboard tools) so the full
// command runner, adapter, and service pipeline is exercised without
// requiring a graphical session.
package clipboard

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeFakeTool creates an executable script named `name` in a temp dir and
// returns its path. The script content is a POSIX shell snippet.
func writeFakeTool(t *testing.T, dir, name, script string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatalf("write fake tool %s: %v", name, err)
	}
	return path
}

// TestIntegration_ReadOrderedFallback verifies that Read tries adapters in
// order and returns the first successful result. The first tool fails with a
// definite error while the second succeeds.
func TestIntegration_ReadOrderedFallback(t *testing.T) {
	dir := t.TempDir()
	// First reader fails with a non-zero exit (definite execution failure).
	writeFakeTool(t, dir, "reader-fail", "echo 'first tool broken' >&2; exit 1")
	// Second reader succeeds.
	writeFakeTool(t, dir, "reader-ok", "echo 'second value'")

	r := OSRunner{}
	svc := NewServiceWithAdapters(
		&commandAdapter{runner: r, read: Command{Name: filepath.Join(dir, "reader-fail")}},
		&commandAdapter{runner: r, read: Command{Name: filepath.Join(dir, "reader-ok")}},
	)
	defer svc.Close()

	got, err := svc.Read(context.Background())
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got != "second value\n" {
		t.Errorf("Read = %q, want %q", got, "second value\n")
	}
}

// TestIntegration_ReadNoTool verifies the no_tool error when the binary does
// not exist anywhere on PATH.
func TestIntegration_ReadNoTool(t *testing.T) {
	r := OSRunner{}
	svc := NewServiceWithAdapters(
		&commandAdapter{runner: r, read: Command{Name: "definitely-missing-clipboard-tool"}},
	)
	defer svc.Close()

	_, err := svc.Read(context.Background())
	if !errors.Is(err, ErrNoTool) {
		t.Fatalf("expected no_tool error, got %v", err)
	}
	// The error message must follow the documented contract prefix.
	if !strings.HasPrefix(err.Error(), "clipboard: no_tool: ") {
		t.Errorf("error %q does not follow the clipboard contract prefix", err.Error())
	}
}

// TestIntegration_ReadTimeout verifies the timeout error code when a reader
// exceeds its deadline.
func TestIntegration_ReadTimeout(t *testing.T) {
	dir := t.TempDir()
	writeFakeTool(t, dir, "slow-reader", "sleep 5")

	r := OSRunner{}
	svc := NewServiceWithAdapters(
		&commandAdapter{runner: r, read: Command{Name: filepath.Join(dir, "slow-reader")}},
	)
	svc.timeout = 100 * time.Millisecond
	defer svc.Close()

	start := time.Now()
	_, err := svc.Read(context.Background())
	elapsed := time.Since(start)

	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("expected timeout error, got %v", err)
	}
	if elapsed > 3*time.Second {
		t.Errorf("Read took %v; timeout should be bounded by the operation context", elapsed)
	}
}

// TestIntegration_UnicodeThroughStdin verifies Unicode text is delivered to
// the writer through stdin, never through command-line arguments.
func TestIntegration_UnicodeThroughStdin(t *testing.T) {
	dir := t.TempDir()
	outFile := filepath.Join(dir, "captured.txt")
	writeFakeTool(t, dir, "writer-capture", "cat > "+outFile)

	r := OSRunner{}
	svc := NewServiceWithAdapters(
		&commandAdapter{runner: r, write: Command{Name: filepath.Join(dir, "writer-capture")}},
	)
	defer svc.Close()

	const text = "héllo 世界 🎉 ño"
	if err := svc.Write(context.Background(), text); err != nil {
		t.Fatalf("Write: %v", err)
	}
	got, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("read captured stdin: %v", err)
	}
	if string(got) != text {
		t.Errorf("captured stdin = %q, want %q", string(got), text)
	}
}

// TestIntegration_WriteAmbiguousTimeoutNoRetry verifies a timed-out write is
// NOT retried on the next writer: the second writer must never be invoked,
// because the first may have already changed the clipboard.
func TestIntegration_WriteAmbiguousTimeoutNoRetry(t *testing.T) {
	dir := t.TempDir()
	secondFile := filepath.Join(dir, "second.txt")
	writeFakeTool(t, dir, "writer-hang", "sleep 5")
	writeFakeTool(t, dir, "writer-second", "echo reached > "+secondFile)

	r := OSRunner{}
	svc := NewServiceWithAdapters(
		&commandAdapter{runner: r, write: Command{Name: filepath.Join(dir, "writer-hang")}},
		&commandAdapter{runner: r, write: Command{Name: filepath.Join(dir, "writer-second")}},
	)
	svc.timeout = 100 * time.Millisecond
	defer svc.Close()

	err := svc.Write(context.Background(), "text")
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("expected timeout error, got %v", err)
	}
	// The second writer must not have run.
	if _, statErr := os.Stat(secondFile); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("second writer was invoked after ambiguous timeout (%v)", statErr)
	}
}

// TestIntegration_WriteFallbackOnDefiniteFailure verifies the writer chain
// falls back to the next writer after a definite (non-ambiguous) failure.
func TestIntegration_WriteFallbackOnDefiniteFailure(t *testing.T) {
	dir := t.TempDir()
	outFile := filepath.Join(dir, "captured.txt")
	// First writer fails with a non-zero exit before consuming stdin.
	writeFakeTool(t, dir, "writer-fail", "exit 3")
	// Second writer captures stdin.
	writeFakeTool(t, dir, "writer-ok", "cat > "+outFile)

	r := OSRunner{}
	svc := NewServiceWithAdapters(
		&commandAdapter{runner: r, write: Command{Name: filepath.Join(dir, "writer-fail")}},
		&commandAdapter{runner: r, write: Command{Name: filepath.Join(dir, "writer-ok")}},
	)
	defer svc.Close()

	if err := svc.Write(context.Background(), "fallback text"); err != nil {
		t.Fatalf("Write: %v", err)
	}
	got, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("read captured stdin: %v", err)
	}
	if string(got) != "fallback text" {
		t.Errorf("captured stdin = %q, want %q", string(got), "fallback text")
	}
}

// TestIntegration_ReadEmptyResultStopsFallback verifies an empty successful
// read is a valid result and must stop the fallback chain.
func TestIntegration_ReadEmptyResultStopsFallback(t *testing.T) {
	dir := t.TempDir()
	secondFile := filepath.Join(dir, "second.txt")
	// First reader succeeds with empty output.
	writeFakeTool(t, dir, "reader-empty", "true")
	// Second reader would create a marker file if invoked.
	writeFakeTool(t, dir, "reader-second", "echo invoked > "+secondFile)

	r := OSRunner{}
	svc := NewServiceWithAdapters(
		&commandAdapter{runner: r, read: Command{Name: filepath.Join(dir, "reader-empty")}},
		&commandAdapter{runner: r, read: Command{Name: filepath.Join(dir, "reader-second")}},
	)
	defer svc.Close()

	got, err := svc.Read(context.Background())
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got != "" {
		t.Errorf("Read = %q, want empty", got)
	}
	if _, statErr := os.Stat(secondFile); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("second reader was invoked after empty success (%v)", statErr)
	}
}

// TestIntegration_ClosedService verifies operations on a closed service
// report the closed error.
func TestIntegration_ClosedService(t *testing.T) {
	dir := t.TempDir()
	writeFakeTool(t, dir, "reader", "echo hi")

	r := OSRunner{}
	svc := NewServiceWithAdapters(
		&commandAdapter{runner: r, read: Command{Name: filepath.Join(dir, "reader")}},
	)
	svc.Close()

	if _, err := svc.Read(context.Background()); !errors.Is(err, ErrClosed) {
		t.Errorf("Read after Close: expected closed error, got %v", err)
	}
	if err := svc.Write(context.Background(), "x"); !errors.Is(err, ErrClosed) {
		t.Errorf("Write after Close: expected closed error, got %v", err)
	}
}

// TestIntegration_AppLifecycleShutdown verifies closing the service twice is
// safe (idempotent), as required by the App shutdown path.
func TestIntegration_AppLifecycleShutdown(t *testing.T) {
	svc := NewService()
	svc.Close()
	svc.Close() // must not panic
}

// TestIntegration_StderrDetailPreserved verifies stderr details from a failed
// native tool are kept in the error message for the frontend.
func TestIntegration_StderrDetailPreserved(t *testing.T) {
	dir := t.TempDir()
	writeFakeTool(t, dir, "noisy-fail", "echo 'cannot open display' >&2; exit 1")

	r := OSRunner{}
	svc := NewServiceWithAdapters(
		&commandAdapter{runner: r, read: Command{Name: filepath.Join(dir, "noisy-fail")}},
	)
	defer svc.Close()

	_, err := svc.Read(context.Background())
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.Is(err, ErrUnknown) {
		t.Errorf("expected unknown error, got %v", err)
	}
	// The native stderr detail should appear somewhere in the message chain.
	if !strings.Contains(err.Error(), "cannot open display") &&
		!strings.Contains(fmt.Sprintf("%v", errors.Unwrap(err)), "cannot open display") {
		t.Errorf("error %v does not preserve the native detail", err)
	}
}
