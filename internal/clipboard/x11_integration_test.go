//go:build integration && linux

package clipboard

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/xgb"
)

// TestX11Reader_NoCookieError verifies that the X11 reader does not fail with
// the "Cannot call 'Check' on a cookie that is not expecting a possible error"
// regression when a real X server is available.
//
// This test requires either:
//  - A running X server with DISPLAY set, OR
//  - Xvfb available to be started in-process.
func TestX11Reader_NoCookieError(t *testing.T) {
	display := ensureXDisplay(t)
	if display == "" {
		t.Skip("no X display available and Xvfb not found")
	}
	t.Setenv("DISPLAY", display)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	r := NewReader()
	_, err := r.Read(ctx)

	// The exact error depends on whether clipboard has content, but it must
	// NOT be the cookie error from using unchecked xgb cookies.
	if err != nil {
		msg := err.Error()
		if strings.Contains(msg, "Cannot call 'Check' on a cookie") {
			t.Fatalf("regression: X11 reader returned cookie error: %v", err)
		}
		// Acceptable errors: ErrNoDisplay, ErrEmptySelection, or timeout.
		if !errors.Is(err, ErrNoDisplay) &&
			!errors.Is(err, ErrEmptySelection) &&
			!strings.Contains(msg, "timed out") {
			t.Fatalf("unexpected error from X11 reader: %v", err)
		}
	}
	// If no error, the clipboard had content — that's also valid.
}

// TestX11Reader_CreateWindowChecked verifies that the X11 reader successfully
// creates a window on the X server (i.e., CreateWindowChecked works). This is
// the specific operation that was broken in issue #97.
func TestX11Reader_CreateWindowChecked(t *testing.T) {
	display := ensureXDisplay(t)
	if display == "" {
		t.Skip("no X display available and Xvfb not found")
	}
	t.Setenv("DISPLAY", display)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	r := NewReader()
	_, err := r.Read(ctx)

	if err == nil {
		// Clipboard had content — success is valid.
		return
	}

	// The key check: the error should NOT mention "create requestor window"
	// combined with the cookie error text. Before the fix, this was the
	// deterministic failure path.
	msg := err.Error()
	if strings.Contains(msg, "create requestor window") &&
		strings.Contains(msg, "Cannot call 'Check' on a cookie") {
		t.Fatalf("CreateWindowChecked regression: %v", err)
	}
}

// ensureXDisplay returns a usable X display string for the test, starting
// Xvfb if needed. Returns "" if no display is available.
func ensureXDisplay(t *testing.T) string {
	t.Helper()

	// If DISPLAY is already set, use it.
	if d := os.Getenv("DISPLAY"); d != "" {
		return d
	}

	// Try to start Xvfb on a random display.
	xvfbPath, err := exec.LookPath("Xvfb")
	if err != nil {
		return ""
	}

	display := ":97" // arbitrary display unlikely to conflict
	cmd := exec.Command(xvfbPath, display, "-screen", "0", "1024x768x24", "-nolisten", "tcp")
	if err := cmd.Start(); err != nil {
		t.Logf("failed to start Xvfb: %v", err)
		return ""
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})

	// Wait for Xvfb to be ready.
	ready := make(chan struct{})
	go func() {
		for {
			// Try connecting to the display.
			if xgbErr := tryXConnect(display); xgbErr == nil {
				close(ready)
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	}()

	select {
	case <-ready:
		return display
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		return ""
	}
}

// tryXConnect attempts a minimal X connection to verify the server is ready.
func tryXConnect(display string) error {
	conn, err := xgb.NewConnDisplay(display)
	if err != nil {
		return err
	}
	defer conn.Close() //nolint:errcheck
	return nil
}
