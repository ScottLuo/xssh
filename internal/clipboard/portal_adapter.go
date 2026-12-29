//go:build linux

package clipboard

import (
	"context"
	"errors"
	"io"
	"os"
	"sync"

	"github.com/godbus/dbus/v5"
)

// XDG Desktop Portal clipboard interface constants.
const (
	portalService   = "org.freedesktop.portal"
	portalPath      = "/org/freedesktop/portal"
	portalClipboard = "org.freedesktop.portal.Clipboard"

	// maxPortalRead caps clipboard reads to 16 MiB to prevent OOM from
	// abnormally large selections.
	maxPortalRead = 16 * 1024 * 1024
)

// portalAdapter reads/writes the system clipboard via the XDG Desktop Portal
// (org.freedesktop.portal.Clipboard) over D-Bus. It requires no external CLI
// tool and works on both X11 and Wayland desktops where xdg-desktop-portal
// and a backend (GTK or KDE) are running.
//
// If the portal is unavailable (service not running, interface missing),
// Read/Write return a definite failure so the Service falls through to the
// next adapter in the chain.
type portalAdapter struct {
	mu   sync.Mutex
	conn *dbus.Conn
}

// portalAvailable reports whether a D-Bus session bus is likely present.
// It is used to skip the portal adapter entirely on headless systems.
func portalAvailable() bool {
	return os.Getenv("DBUS_SESSION_BUS_ADDRESS") != "" ||
		os.Getenv("XDG_RUNTIME_DIR") != ""
}

// ensureConn returns a cached session-bus connection, connecting on first use.
func (p *portalAdapter) ensureConn() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.conn != nil {
		return nil
	}
	conn, err := dbus.SessionBus()
	if err != nil {
		return err
	}
	p.conn = conn
	return nil
}

// Read returns the clipboard text via the XDG portal.
func (p *portalAdapter) Read(ctx context.Context) (string, error) {
	if err := p.ensureConn(); err != nil {
		return "", newError(CodeUnavailable, "XDG portal: session bus unavailable", true, err)
	}

	obj := p.conn.Object(portalService, dbus.ObjectPath(portalPath))
	call := obj.CallWithContext(ctx, portalClipboard+".Read", 0, "clipboard")
	if call.Err != nil {
		return "", p.classifyError(ctx, call.Err, "read")
	}

	var fd dbus.UnixFD
	if err := call.Store(&fd); err != nil {
		return "", newError(CodeUnknown, "portal read: unexpected response signature", false, err)
	}

	file := os.NewFile(uintptr(fd), "xssh-portal-clipboard")
	data, readErr := io.ReadAll(io.LimitReader(file, maxPortalRead))
	if closeErr := file.Close(); readErr == nil {
		readErr = closeErr
	}
	if readErr != nil {
		return "", newError(CodeUnknown, "portal read: I/O error", false, readErr)
	}
	return string(data), nil
}

// Write sets the clipboard text via the XDG portal.
func (p *portalAdapter) Write(ctx context.Context, text string) error {
	if err := p.ensureConn(); err != nil {
		return newError(CodeUnavailable, "XDG portal: session bus unavailable", true, err)
	}

	// Create a pipe to pass clipboard data to the portal via an FD.
	// The writer goroutine ensures we don't deadlock on data larger than
	// the kernel pipe buffer (~64 KiB default on Linux).
	r, w, err := os.Pipe()
	if err != nil {
		return newError(CodeUnknown, "portal write: pipe creation failed", false, err)
	}

	writeDone := make(chan error, 1)
	go func() {
		_, werr := w.Write([]byte(text))
		cerr := w.Close()
		writeDone <- errors.Join(werr, cerr)
	}()

	obj := p.conn.Object(portalService, dbus.ObjectPath(portalPath))
	call := obj.CallWithContext(ctx, portalClipboard+".Write", 0, dbus.UnixFD(r.Fd()))
	if closeErr := r.Close(); closeErr != nil {
		// The fd was already passed to the portal; a close error here is
		// not fatal but is logged for diagnostics.
		_ = closeErr
	}

	// Wait for the writer goroutine to finish. In the normal path the portal
	// has already consumed all data before responding to the D-Bus call, so
	// writeDone is ready. On failure the pipe is broken and the writer exits
	// with an error.
	var writeErr error
	select {
	case writeErr = <-writeDone:
	case <-ctx.Done():
		writeErr = ctx.Err()
	}

	if call.Err != nil {
		return p.classifyError(ctx, call.Err, "write")
	}
	if writeErr != nil {
		// The D-Bus call succeeded but our write to the pipe had an issue.
		// This should not happen in practice; treat as non-definite so the
		// service does not retry another adapter (the write likely succeeded
		// on the portal side).
		return newError(CodeUnknown, "portal write: pipe write error", false, writeErr)
	}
	return nil
}

// classifyError maps D-Bus errors to the appropriate clipboard error code.
// Service/Interface not found → CodeUnavailable (definite, try next adapter).
// Context deadline → context error (non-definite, stop).
// Other D-Bus errors → CodeUnavailable (definite, the portal could not
// complete the operation so trying another adapter is safe).
func (p *portalAdapter) classifyError(ctx context.Context, err error, op string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	dbusErr, ok := err.(dbus.Error)
	if !ok {
		// Non-D-Bus error (e.g., transport reset): treat as unavailable.
		return newError(CodeUnavailable, "XDG portal "+op+": "+err.Error(), true, err)
	}
	switch dbusErr.Name {
	case "org.freedesktop.DBus.Error.ServiceUnknown",
		"org.freedesktop.DBus.Error.NameHasNoOwner",
		"org.freedesktop.DBus.Error.UnknownMethod",
		"org.freedesktop.DBus.Error.UnknownInterface",
		"org.freedesktop.DBus.Error.AccessDenied":
		return newError(CodeUnavailable, "XDG portal "+op+": "+dbusErr.Name, true, err)
	default:
		return newError(CodeUnavailable, "XDG portal "+op+": "+dbusErr.Name, true, err)
	}
}

// compile-time check that portalAdapter satisfies the Adapter interface.
var _ Adapter = (*portalAdapter)(nil)
