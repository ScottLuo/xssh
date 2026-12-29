//go:build linux

package clipboard

import (
	"context"
	"errors"
	"log"
	"os"
	"strings"
)

// x11Adapter implements the Adapter interface using the pure-Go X11 selection
// reader for Read and the pure-Go X11 selection owner (x11Writer) for Write.
// Both operate over the X protocol directly and require no external CLI tool.
// It is ordered before the xsel fallback in the X11 adapter chain.
type x11Adapter struct {
	writer x11WriterIface
	reader x11Reader
}

// x11Reader is the read-only interface used by x11Adapter, allowing tests
// to inject a stub.
type x11Reader interface {
	Read(ctx context.Context) (string, error)
}

// x11WriterIface is the write-only interface used by x11Adapter, allowing tests
// to inject a stub that stands in for the pure-Go X11 selection owner.
type x11WriterIface interface {
	write(ctx context.Context, text string) error
}

func (a *x11Adapter) Read(ctx context.Context) (string, error) {
	text, err := a.reader.Read(ctx)
	if err == nil {
		if text != "" {
			log.Printf("clipboard: x11Adapter: read %d bytes via pure-Go X11 reader", len(text))
		}
		return text, nil
	}
	if errors.Is(err, ErrEmptySelection) {
		// X11 connection succeeded but the selection is empty.
		// This is a valid "empty clipboard" result, not an error.
		return "", nil
	}
	if errors.Is(err, ErrNoDisplay) {
		// No X display reachable; definite failure so the service can
		// try the next adapter (e.g. xsel).
		return "", newError(CodeUnavailable, "no X11 display available", true, err)
	}
	// Other errors (timeout, connection reset, etc.) are ambiguous.
	// The service will stop the fallback chain to avoid a duplicate write.
	return "", newError(CodeUnknown, "X11 selection read failed: "+err.Error(), false, err)
}

func (a *x11Adapter) Write(ctx context.Context, text string) error {
	// The pure-Go selection owner claims CLIPBOARD ownership on a live window
	// and serves the stored text to requesting applications, matching the
	// detached-ownership semantic that `xclip -silent` / `xsel` provide. No
	// external CLI tool is required.
	return a.writer.write(ctx, text)
}

// Close releases the pure-Go X11 selection owner's display connection (and
// therefore the CLIPBOARD ownership) when the service shuts down. Writers that
// do not hold a persistent resource (e.g. test stubs) are left untouched.
func (a *x11Adapter) Close() {
	if c, ok := a.writer.(interface{ close() }); ok {
		c.close()
	}
}

// platformAdapters detects the active graphical session and orders the XDG
// Desktop Portal before command adapters. The portal works on both X11 and
// Wayland without external CLI tools. For X11 sessions, the pure-Go reader
// is the first X11-specific adapter, eliminating the dependency on external
// CLI tools for the common read path.
func platformAdapters(runner Runner) []Adapter {
	var adapters []Adapter
	// XDG Desktop Portal: zero external tool, works on both X11 and Wayland.
	// Only included when a session bus is likely present.
	if portalAvailable() {
		adapters = append(adapters, &portalAdapter{})
	}
	if waylandSession() {
		adapters = append(adapters, &commandAdapter{
			runner: runner,
			read: Command{
				Name: "wl-paste",
				Args: []string{"--no-newline"},
			},
			write: Command{
				Name: "wl-copy",
				// Do not use --foreground: wl-copy's default detached mode
				// retains selection ownership after the parent exits.
			},
		})
	}
	if x11Session() {
		adapters = append(adapters,
			&x11Adapter{
				writer: newX11Writer(),
				reader: NewReader(),
			},
			&commandAdapter{
				runner: runner,
				read: Command{
					Name: "xsel",
					Args: []string{"--clipboard", "--output"},
				},
				write: Command{
					Name: "xsel",
					Args: []string{"--clipboard", "--input"},
					// xsel detaches by default; never request --nodetach.
				},
			},
		)
	}
	return adapters
}

// waylandSession reports whether the session is Wayland. This checks both
// XDG_SESSION_TYPE (the standard indicator) and WAYLAND_DISPLAY (set by the
// compositor on all Wayland sessions, even when XDG_SESSION_TYPE is absent
// or non-standard). WAYLAND_DISPLAY is the more reliable signal: it is set
// by the compositor (mutter, kwin, sway, etc.) in the environment of all
// GUI processes on a Wayland session, whereas XDG_SESSION_TYPE may be
// missing when the app is launched from a systemd service, a container,
// or a display manager that does not propagate it.
func waylandSession() bool {
	if strings.EqualFold(os.Getenv("XDG_SESSION_TYPE"), "wayland") {
		return true
	}
	return os.Getenv("WAYLAND_DISPLAY") != ""
}

// x11Session reports whether an X11 display is reachable. This includes:
//   - Native X11 sessions (XDG_SESSION_TYPE=x11)
//   - Wayland sessions with XWayland (DISPLAY is set even on Wayland)
//
// XWayland provides a full X server, so the pure-Go X11 reader and xsel
// remain usable fallbacks on Wayland desktops.
func x11Session() bool {
	return os.Getenv("DISPLAY") != "" || strings.EqualFold(os.Getenv("XDG_SESSION_TYPE"), "x11")
}
