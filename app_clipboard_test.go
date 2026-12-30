//go:build integration

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/scottluo/xssh/internal/clipboard"
)

// writeFakeTool installs a small executable script in dir that shadows a real
// clipboard tool. The body uses absolute paths only, so it works even when
// the test replaces PATH with dir alone.
func writeFakeTool(t *testing.T, dir, name, body string) {
	t.Helper()
	path := filepath.Join(dir, name)
	script := "#!/bin/sh\n" + body + "\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake tool %s: %v", name, err)
	}
}

// newClipboardApp returns an App whose clipboard service uses the default
// platform adapters, so the App wiring itself is exercised.
func newClipboardApp(t *testing.T) *App {
	t.Helper()
	a := newTestApp(t)
	if a.clipboard == nil {
		t.Fatal("App.clipboard service is not injected")
	}
	return a
}

func TestApp_ReadClipboard_ReturnsValue(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skipf("Linux-only test, skipping on %s", runtime.GOOS)
	}
	// Force an X11 session with a fake xsel so no host tools are required.
	t.Setenv("XDG_SESSION_TYPE", "x11")
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("DISPLAY", "")
	toolDir := t.TempDir()
	writeFakeTool(t, toolDir, "xclip", "exit 1")
	writeFakeTool(t, toolDir, "xsel", "printf 'host clipboard value'")
	t.Setenv("PATH", toolDir)

	a := newClipboardApp(t)
	got, err := a.ReadClipboard()
	if err != nil {
		t.Fatalf("ReadClipboard: %v", err)
	}
	if got != "host clipboard value" {
		t.Errorf("ReadClipboard = %q, want %q", got, "host clipboard value")
	}
}

func TestApp_ReadClipboard_NoTool(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skipf("Linux-only test, skipping on %s", runtime.GOOS)
	}
	// Force an X11 session with no tools on PATH: no_tool is expected.
	t.Setenv("XDG_SESSION_TYPE", "x11")
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("DISPLAY", "")
	t.Setenv("PATH", t.TempDir())

	a := newClipboardApp(t)
	_, err := a.ReadClipboard()
	if !errors.Is(err, clipboard.ErrNoTool) {
		t.Errorf("expected no_tool, got %v", err)
	}
	if err != nil && !strings.HasPrefix(err.Error(), "clipboard: no_tool:") {
		t.Errorf("error %q must follow the clipboard: <code>: <detail> contract", err)
	}
}

func TestApp_Clipboard_AfterClose(t *testing.T) {
	a := newClipboardApp(t)
	a.clipboard.Close()
	if _, err := a.ReadClipboard(); !errors.Is(err, clipboard.ErrClosed) {
		t.Errorf("ReadClipboard after Close: expected closed error, got %v", err)
	}
	if err := a.WriteClipboard("hello"); !errors.Is(err, clipboard.ErrClosed) {
		t.Errorf("WriteClipboard after Close: expected closed error, got %v", err)
	}
}

func TestApp_Clipboard_CancelledContext(t *testing.T) {
	a := newClipboardApp(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	a.ctx = ctx

	if _, err := a.ReadClipboard(); !errors.Is(err, clipboard.ErrClosed) {
		t.Errorf("ReadClipboard with cancelled ctx: expected closed error, got %v", err)
	}
	if err := a.WriteClipboard("x"); !errors.Is(err, clipboard.ErrClosed) {
		t.Errorf("WriteClipboard with cancelled ctx: expected closed error, got %v", err)
	}
}

// TestApp_WriteClipboard_LinuxFake verifies WriteClipboard delivers Unicode
// text to the writer tool through stdin, never through CLI arguments. With
// DISPLAY empty the pure-Go X11 selection owner cannot open a display, so the
// write falls through to the xsel fallback — exactly the path exercised here.
func TestApp_WriteClipboard_LinuxFake(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skipf("Linux-only test, skipping on %s", runtime.GOOS)
	}
	// Force an X11 session with no reachable display so the pure-Go X11 owner
	// fails and the xsel command adapter handles the write.
	t.Setenv("XDG_SESSION_TYPE", "x11")
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("DISPLAY", "")

	toolDir := t.TempDir()
	outFile := filepath.Join(toolDir, "stdin.txt")
	// xsel writes stdin to a marker file so the test can verify content.
	// Only absolute paths are used: PATH is replaced with toolDir below.
	writeFakeTool(t, toolDir, "xsel", "/bin/cat > "+outFile)
	t.Setenv("PATH", toolDir)

	a := newClipboardApp(t)

	const text = "héllo 世界 🎉"
	if err := a.WriteClipboard(text); err != nil {
		t.Fatalf("WriteClipboard: %v", err)
	}
	got, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("read captured stdin: %v", err)
	}
	if string(got) != text {
		t.Errorf("stdin content = %q, want %q", string(got), text)
	}
}

// TestApp_ReadClipboard_LinuxFallback verifies ordered read fallback on Linux:
// when the first reader fails definitively (missing tool), the second is tried.
func TestApp_ReadClipboard_LinuxFallback(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skipf("Linux-only test, skipping on %s", runtime.GOOS)
	}
	t.Setenv("XDG_SESSION_TYPE", "x11")
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("DISPLAY", "")

	toolDir := t.TempDir()
	// Only xsel exists; xclip is missing, so the xclip reader must fail and
	// the service must fall back to xsel.
	writeFakeTool(t, toolDir, "xsel", "/bin/cat "+filepath.Join(toolDir, "value.txt"))
	if err := os.WriteFile(filepath.Join(toolDir, "value.txt"), []byte("xsel value"), 0o644); err != nil {
		t.Fatalf("seed value file: %v", err)
	}
	t.Setenv("PATH", toolDir)

	a := newClipboardApp(t)
	got, err := a.ReadClipboard()
	if err != nil {
		t.Fatalf("ReadClipboard with fallback: %v", err)
	}
	if got != "xsel value" {
		t.Errorf("ReadClipboard = %q, want %q", got, "xsel value")
	}
}