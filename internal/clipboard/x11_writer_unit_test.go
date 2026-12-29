//go:build linux && unit

package clipboard

import (
	"context"
	"errors"
	"testing"
)

// TestX11Writer_NoDisplay verifies the pure-Go X11 selection owner surfaces a
// missing display as a definite unavailable error. This mirrors the user
// scenario where X11 detection is active but no display socket is reachable:
// the write must not report no_tool (an external-tool condition); instead it
// must be a definite failure so the service can fall through to the next
// adapter (xsel) or report an actionable unavailable/unknown error.
func TestX11Writer_NoDisplay(t *testing.T) {
	t.Setenv("DISPLAY", "")
	t.Setenv("XDG_SESSION_TYPE", "x11")
	t.Setenv("WAYLAND_DISPLAY", "")

	w := newX11Writer()
	err := w.write(context.Background(), "hello")
	if err == nil {
		t.Fatal("write with no display: expected error, got nil")
	}
	var clipErr *Error
	if !errors.As(err, &clipErr) {
		t.Fatalf("expected *Error, got %T: %v", err, err)
	}
	if clipErr.Code != CodeUnavailable {
		t.Errorf("code = %q, want %q", clipErr.Code, CodeUnavailable)
	}
	if !clipErr.Definite {
		t.Error("no-display write must be a definite failure so the service can try the next adapter")
	}
	// A failed first write must not leave a dangling connection.
	if w.conn != nil {
		t.Error("write failed but a connection was retained")
	}
}

// TestX11Writer_CloseIdempotent verifies close() is safe to call multiple times
// and safe when no connection was ever opened.
func TestX11Writer_CloseIdempotent(t *testing.T) {
	w := newX11Writer()
	w.close() // no connection opened; must not panic
	w.close() // idempotent; must not panic
}

// TestX11Writer_CloseReleases verifies that Close() on an x11Adapter whose
// writer is a pure-Go owner releases the connection. Without a display the
// writer has no connection, so this asserts the type-assertion path is safe.
func TestX11Writer_CloseReleases(t *testing.T) {
	w := newX11Writer()
	a := &x11Adapter{writer: w}
	a.Close() // must not panic
}
