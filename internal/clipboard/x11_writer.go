//go:build linux

package clipboard

import (
	"context"
	"log"
	"os"
	"sync"

	"github.com/BurntSushi/xgb"
	"github.com/BurntSushi/xgb/xproto"
)

// selectionEventMask is the X11 event mask for SelectionRequest (1<<26) and
// SelectionClear (1<<25) events. These are not exposed as named constants by
// the xproto package, so they are defined here from the core X11 protocol.
const selectionEventMask = (1 << 26) | (1 << 25)

// x11Writer is a pure-Go X11 CLIPBOARD selection owner. It writes the clipboard
// by claiming selection ownership on a live window and answering the
// SelectionRequest events that requesting applications send, exactly the way a
// native clipboard manager does. It requires no external CLI tool.
//
// The selection is served for the lifetime of the connection (until close), so
// the written text remains owned by xssh and stays available for subsequent
// paste requests from other applications, matching the detached-ownership
// semantic that `xclip -silent` / `xsel --clipboard` provide.
type x11Writer struct {
	mu     sync.Mutex
	once   sync.Once
	conn   *xgb.Conn
	window xproto.Window

	pending []byte // current CLIPBOARD payload (served to requesters)
}

func newX11Writer() *x11Writer {
	return &x11Writer{}
}

// write atomically publishes text as the CLIPBOARD payload. The first call
// lazily opens a display connection, creates the owner window, and claims the
// selection; subsequent calls only update the payload.
func (w *x11Writer) write(ctx context.Context, text string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.ensureOwner(ctx); err != nil {
		return err
	}
	w.pending = []byte(text)
	log.Printf("xssh: clipboard: pure-Go X11 owner published %d bytes to CLIPBOARD", len(w.pending))
	return nil
}

// ensureOwner opens the connection and claims the CLIPBOARD selection on the
// owner window on first use. All requests run under w.mu so only one goroutine
// can open the connection.
func (w *x11Writer) ensureOwner(ctx context.Context) error {
	if w.conn != nil {
		return nil
	}
	conn, err := xgb.NewConnDisplay(os.Getenv("DISPLAY"))
	if err != nil {
		return &Error{Code: CodeUnavailable, Detail: "no X11 display available for write: " + err.Error(), Definite: true, Err: err}
	}

	id, err := conn.NewId()
	if err != nil {
		conn.Close() //nolint:errcheck
		return &Error{Code: CodeUnknown, Detail: "generate XID: " + err.Error(), Definite: true, Err: err}
	}
	w.window = xproto.Window(id)

	if err := xproto.CreateWindow(conn, 0, w.window, xproto.Window(0), 0, 0, 1, 1, 0,
		xproto.WindowClassInputOnly, 0,
		xproto.CwEventMask, []uint32{selectionEventMask}).Check(); err != nil {
		conn.Close() //nolint:errcheck
		return &Error{Code: CodeUnknown, Detail: "create clipboard owner window: " + err.Error(), Definite: true, Err: err}
	}

	// Claim ownership: the X server sends a SelectionClear event to the previous
	// owner, so xssh takes over the clipboard atomically.
	if err := xproto.SetSelectionOwner(conn, w.window, atomClipboard, xproto.TimeCurrentTime).Check(); err != nil {
		conn.Close() //nolint:errcheck
		return &Error{Code: CodeUnknown, Detail: "claim CLIPBOARD ownership: " + err.Error(), Definite: true, Err: err}
	}

	w.conn = conn
	// The event loop outlives any single clipboard operation; it is torn down
	// explicitly by close() (or when the display connection drops), not by the
	// per-operation context, so ownership persists across copies.
	go w.eventLoop(context.Background())
	return nil
}

// eventLoop answers selection requests until the connection is closed.
func (w *x11Writer) eventLoop(ctx context.Context) {
	conn := w.conn
	for {
		if ctx.Err() != nil {
			return
		}
		ev, err := conn.WaitForEvent()
		if err != nil {
			// Connection closed (or an I/O failure): the owner no longer exists.
			return
		}
		switch e := ev.(type) {
		case xproto.SelectionRequestEvent:
			w.handleSelectionRequest(conn, e)
		case xproto.SelectionClearEvent:
			// Another application took ownership; our window is released.
			// Nothing further is required on our side.
		}
	}
}

// handleSelectionRequest serves the requested target from the stored payload.
func (w *x11Writer) handleSelectionRequest(conn *xgb.Conn, req xproto.SelectionRequestEvent) {
	if req.Property == 0 {
		return
	}
	w.mu.Lock()
	data := w.pending
	w.mu.Unlock()
	// Store the data as a property on the requester's window, with the property
	// type set to the requested target and an 8-bit (byte) format.
	xproto.ChangeProperty(conn, xproto.PropModeReplace, req.Requestor, req.Property,
		req.Target, 8, uint32(len(data)), data)
	w.notify(conn, req, req.Property)
}

// notify sends a synthetic SelectionNotify event to the requester.
func (w *x11Writer) notify(conn *xgb.Conn, req xproto.SelectionRequestEvent, property xproto.Atom) {
	ev := xproto.SelectionNotifyEvent{
		Time:      xproto.TimeCurrentTime,
		Requestor: req.Requestor,
		Selection: req.Selection,
		Target:    req.Target,
		Property:  property,
	}
	// SendEvent delivers the event to the requester window.
	_ = xproto.SendEvent(conn, false, req.Requestor, 0, string(ev.Bytes()))
}

// close releases the display connection. Closing it destroys the owner window,
// which the X server resolves by clearing the CLIPBOARD ownership (other
// applications are notified that the selection is no longer owned).
func (w *x11Writer) close() {
	w.once.Do(func() {
		w.mu.Lock()
		conn := w.conn
		w.conn = nil
		w.mu.Unlock()
		if conn != nil {
			conn.Close() //nolint:errcheck // close error is not actionable
		}
	})
}
