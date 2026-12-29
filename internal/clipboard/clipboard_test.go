//go:build unit

package clipboard

import (
	"context"
	"errors"
	"testing"
)

// TestReaderRead_NoDisplay verifies that Read returns ErrNoDisplay when the
// DISPLAY environment variable is empty (headless environment).
func TestReaderRead_NoDisplay(t *testing.T) {
	t.Setenv("DISPLAY", "")

	r := NewReader()
	_, err := r.Read(context.Background())

	if err == nil {
		t.Fatal("expected error for empty DISPLAY, got nil")
	}
	if !errors.Is(err, ErrNoDisplay) {
		t.Errorf("expected ErrNoDisplay, got %v", err)
	}
}

// TestReaderRead_ContextCancelled verifies that Read respects context
// cancellation. We set a fake DISPLAY value that points nowhere; the
// connection attempt should fail or be cancelled.
func TestReaderRead_ContextCancelled(t *testing.T) {
	t.Setenv("DISPLAY", ":99")

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel immediately

	r := NewReader()
	_, err := r.Read(ctx)

	// We expect either ErrNoDisplay (can't connect) or a context error.
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	// The exact error type depends on how fast the connection fails;
	// we just verify it's not nil and not a success.
}

// TestErrors verifies the exported error values are distinct and non-nil.
func TestErrors(t *testing.T) {
	if ErrNoDisplay == nil || ErrEmptySelection == nil {
		t.Fatal("exported errors must not be nil")
	}
	if errors.Is(ErrNoDisplay, ErrEmptySelection) {
		t.Error("ErrNoDisplay and ErrEmptySelection must be distinct")
	}
}