//go:build linux && unit

package clipboard

import (
	"context"
	"errors"
	"testing"
)

// stubReader is a fake x11Reader for testing x11Adapter.
type stubReader struct {
	result string
	err    error
}

func (s *stubReader) Read(_ context.Context) (string, error) {
	return s.result, s.err
}

// stubX11Writer is a fake x11WriterIface for testing x11Adapter.Write.
type stubX11Writer struct {
	err    error
	last   string
	called bool
}

func (s *stubX11Writer) write(_ context.Context, text string) error {
	s.called = true
	s.last = text
	return s.err
}

func TestX11Adapter_Read_Success(t *testing.T) {
	a := &x11Adapter{
		reader: &stubReader{result: "hello world"},
	}
	got, err := a.Read(context.Background())
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got != "hello world" {
		t.Errorf("Read = %q, want %q", got, "hello world")
	}
}

func TestX11Adapter_Read_EmptySelection(t *testing.T) {
	// ErrEmptySelection is a valid "clipboard is empty" result, not an error.
	a := &x11Adapter{
		reader: &stubReader{err: ErrEmptySelection},
	}
	got, err := a.Read(context.Background())
	if err != nil {
		t.Fatalf("Read: expected nil error for empty selection, got %v", err)
	}
	if got != "" {
		t.Errorf("Read = %q, want empty", got)
	}
}

func TestX11Adapter_Read_NoDisplay(t *testing.T) {
	a := &x11Adapter{
		reader: &stubReader{err: errors.Join(ErrNoDisplay, errors.New("connection refused"))},
	}
	_, err := a.Read(context.Background())
	if err == nil {
		t.Fatal("Read: expected error, got nil")
	}
	var clipErr *Error
	if !errors.As(err, &clipErr) {
		t.Fatalf("expected *Error, got %T: %v", err, err)
	}
	if clipErr.Code != CodeUnavailable {
		t.Errorf("code = %q, want %q", clipErr.Code, CodeUnavailable)
	}
	if !clipErr.Definite {
		t.Error("NoDisplay must be a definite failure so the service can try the next adapter")
	}
}

func TestX11Adapter_Read_UnknownError(t *testing.T) {
	a := &x11Adapter{
		reader: &stubReader{err: errors.New("timeout waiting for selection")},
	}
	_, err := a.Read(context.Background())
	if err == nil {
		t.Fatal("Read: expected error, got nil")
	}
	var clipErr *Error
	if !errors.As(err, &clipErr) {
		t.Fatalf("expected *Error, got %T: %v", err, err)
	}
	if clipErr.Code != CodeUnknown {
		t.Errorf("code = %q, want %q", clipErr.Code, CodeUnknown)
	}
	if clipErr.Definite {
		t.Error("unknown error must be ambiguous so the service stops the fallback chain")
	}
}

func TestX11Adapter_Write(t *testing.T) {
	const text = "test clipboard content"
	w := &stubX11Writer{}
	a := &x11Adapter{writer: w}
	if err := a.Write(context.Background(), text); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if !w.called {
		t.Fatal("Write: expected the x11 writer to be called")
	}
	if w.last != text {
		t.Errorf("writer received %q, want %q", w.last, text)
	}
}

func TestX11Adapter_Write_Failure(t *testing.T) {
	w := &stubX11Writer{err: errors.New("no X11 display available")}
	a := &x11Adapter{writer: w}
	err := a.Write(context.Background(), "text")
	if err == nil {
		t.Fatal("Write: expected error, got nil")
	}
	if !w.called {
		t.Fatal("Write: expected the x11 writer to be called")
	}
}

func TestX11Adapter_Close(t *testing.T) {
	// Close on an adapter with a writer that supports close() must not panic.
	w := &stubX11Writer{}
	a := &x11Adapter{writer: w}
	a.Close() // must not panic

	// A writer without a close method must be handled gracefully.
	a2 := &x11Adapter{writer: &noCloseWriter{}}
	a2.Close() // must not panic
}

// noCloseWriter is a writer stub without a close method, verifying the
// Close() type-assertion handles missing methods gracefully.
type noCloseWriter struct{}

func (n *noCloseWriter) write(context.Context, string) error { return nil }

func TestPlatformAdapters_X11Session(t *testing.T) {
	// Force X11 session by setting DISPLAY and clearing XDG_SESSION_TYPE.
	t.Setenv("DISPLAY", ":0")
	t.Setenv("XDG_SESSION_TYPE", "")
	t.Setenv("WAYLAND_DISPLAY", "")

	adapters := platformAdapters(&stubRunner{})
	if len(adapters) != 2 {
		t.Fatalf("expected 2 adapters (x11Adapter + xsel fallback), got %d", len(adapters))
	}
	if _, ok := adapters[0].(*x11Adapter); !ok {
		t.Errorf("first X11 adapter must be *x11Adapter, got %T", adapters[0])
	}
	if _, ok := adapters[1].(*commandAdapter); !ok {
		t.Errorf("second adapter must be *commandAdapter (xsel), got %T", adapters[1])
	}
}

func TestPlatformAdapters_WaylandSession(t *testing.T) {
	// Pure Wayland: no DISPLAY set, so only wl-paste/wl-copy.
	t.Setenv("XDG_SESSION_TYPE", "wayland")
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")

	adapters := platformAdapters(&stubRunner{})
	if len(adapters) != 1 {
		t.Fatalf("expected 1 adapter (wl-paste/wl-copy), got %d", len(adapters))
	}
	if _, ok := adapters[0].(*commandAdapter); !ok {
		t.Errorf("Wayland adapter must be *commandAdapter, got %T", adapters[0])
	}
}

func TestPlatformAdapters_WaylandWithXWayland(t *testing.T) {
	// Wayland session with XWayland available (DISPLAY is set).
	// Adapters should include wl-paste first, then x11Adapter, then xsel.
	t.Setenv("XDG_SESSION_TYPE", "wayland")
	t.Setenv("DISPLAY", ":0")
	t.Setenv("WAYLAND_DISPLAY", "")

	adapters := platformAdapters(&stubRunner{})
	if len(adapters) != 3 {
		t.Fatalf("expected 3 adapters (wl-paste + x11Adapter + xsel), got %d", len(adapters))
	}
	if _, ok := adapters[0].(*commandAdapter); !ok {
		t.Errorf("first adapter must be *commandAdapter (wl-paste), got %T", adapters[0])
	}
	if _, ok := adapters[1].(*x11Adapter); !ok {
		t.Errorf("second adapter must be *x11Adapter, got %T", adapters[1])
	}
	if _, ok := adapters[2].(*commandAdapter); !ok {
		t.Errorf("third adapter must be *commandAdapter (xsel), got %T", adapters[2])
	}
}

func TestPlatformAdapters_NoSession(t *testing.T) {
	t.Setenv("DISPLAY", "")
	t.Setenv("XDG_SESSION_TYPE", "")
	t.Setenv("WAYLAND_DISPLAY", "")

	adapters := platformAdapters(&stubRunner{})
	if len(adapters) != 0 {
		t.Fatalf("expected 0 adapters in headless mode, got %d", len(adapters))
	}
}

func TestPlatformAdapters_WaylandDisplayOnly(t *testing.T) {
	// Simulate: WAYLAND_DISPLAY set, DISPLAY unset, XDG_SESSION_TYPE unset.
	// This reproduces the #90 bug scenario where a Wayland compositor sets
	// WAYLAND_DISPLAY but XDG_SESSION_TYPE is missing or non-standard.
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	t.Setenv("DISPLAY", "")
	t.Setenv("XDG_SESSION_TYPE", "")

	adapters := platformAdapters(&stubRunner{})
	if len(adapters) != 1 {
		t.Fatalf("expected 1 adapter (wl-paste/wl-copy), got %d", len(adapters))
	}
	if _, ok := adapters[0].(*commandAdapter); !ok {
		t.Errorf("Wayland adapter must be *commandAdapter, got %T", adapters[0])
	}
}

func TestPlatformAdapters_WaylandDisplayWithXWayland(t *testing.T) {
	// Simulate: WAYLAND_DISPLAY and DISPLAY both set, XDG_SESSION_TYPE unset.
	// This covers the XWayland scenario where the compositor sets
	// WAYLAND_DISPLAY but XDG_SESSION_TYPE is not propagated.
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	t.Setenv("DISPLAY", ":0")
	t.Setenv("XDG_SESSION_TYPE", "")

	adapters := platformAdapters(&stubRunner{})
	if len(adapters) != 3 {
		t.Fatalf("expected 3 adapters (wl-paste + x11Adapter + xsel), got %d", len(adapters))
	}
	if _, ok := adapters[0].(*commandAdapter); !ok {
		t.Errorf("first adapter must be *commandAdapter (wl-paste), got %T", adapters[0])
	}
	if _, ok := adapters[1].(*x11Adapter); !ok {
		t.Errorf("second adapter must be *x11Adapter, got %T", adapters[1])
	}
	if _, ok := adapters[2].(*commandAdapter); !ok {
		t.Errorf("third adapter must be *commandAdapter (xsel), got %T", adapters[2])
	}
}
