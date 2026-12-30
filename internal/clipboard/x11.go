//go:build linux

package clipboard

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/BurntSushi/xgb"
	"github.com/BurntSushi/xgb/xproto"
)

// Well-known X11 atom values (fixed by the X protocol specification).
const (
	atomClipboard  = xproto.Atom(62) // CLIPBOARD
	atomPrimary    = xproto.Atom(1)  // PRIMARY
	atomUtf8String = xproto.Atom(31) // UTF8_STRING
)

// readTimeout bounds how long we wait for SelectionNotify before giving up.
const readTimeout = 3 * time.Second

// maxDataBytes caps the total clipboard data read (hostile-server guard).
const maxDataBytes = 16 << 20 // 16 MiB

// Reader reads text from the X11 CLIPBOARD (falling back to PRIMARY) selection
// by speaking the X selection protocol directly over a short-lived connection.
// It holds no persistent state between calls.
type Reader struct{}

// NewReader creates a pure-Go X11 selection reader.
func NewReader() *Reader { return &Reader{} }

// Read returns the text currently stored in the X11 clipboard.
//
// Strategy:
//  1. Try the CLIPBOARD selection.
//  2. If CLIPBOARD yields no text (empty or unowned), try PRIMARY
//     (primary-selection copy semantics).
//
// It returns ErrNoDisplay when no X display is reachable, and
// ErrEmptySelection when both selections contain no text.
func (r *Reader) Read(ctx context.Context) (string, error) {
	conn, err := xgb.NewConnDisplay(os.Getenv("DISPLAY"))
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrNoDisplay, err)
	}
	defer conn.Close() //nolint:errcheck // close error is not actionable

	// Bound the whole operation by the caller's context: close the
	// connection from a watchdog goroutine so blocking event reads unblock.
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			// Closing the connection unblocks pending WaitForEvent calls.
			conn.Close() //nolint:errcheck
		case <-done:
		}
	}()

	utf8, err := xproto.InternAtom(conn, false, uint16(len("UTF8_STRING")), "UTF8_STRING").Reply()
	if err != nil {
		return "", fmt.Errorf("intern UTF8_STRING: %w", err)
	}

	// Create a hidden InputOnly window to receive selection data.
	id, err := conn.NewId()
	if err != nil {
		return "", fmt.Errorf("generate XID: %w", err)
	}
	requestor := xproto.Window(id)
	if err := xproto.CreateWindowChecked(conn, 0, requestor, xproto.Window(0), 0, 0, 1, 1, 0,
		xproto.WindowClassInputOnly, 0, 0, nil).Check(); err != nil {
		return "", fmt.Errorf("create requestor window: %w", err)
	}
	defer xproto.DestroyWindowChecked(conn, requestor).Check() //nolint:errcheck

	text, err := r.getSelection(conn, requestor, atomClipboard, utf8.Atom)
	switch {
	case err == nil && text != "":
		log.Printf("xssh: clipboard: read %d bytes from CLIPBOARD selection", len(text))
		return text, nil
	case err != nil && !errors.Is(err, ErrEmptySelection):
		log.Printf("xssh: clipboard: CLIPBOARD read failed: %v; trying PRIMARY", err)
	}

	text, err = r.getSelection(conn, requestor, atomPrimary, utf8.Atom)
	if err != nil {
		return "", err
	}
	if text == "" {
		return "", ErrEmptySelection
	}
	log.Printf("xssh: clipboard: read %d bytes from PRIMARY selection", len(text))
	return text, nil
}

// getSelection fetches the text data of the given selection atom using
// requestor as the client window. It returns ErrEmptySelection when the
// selection is unowned or contains no data.
func (r *Reader) getSelection(conn *xgb.Conn, requestor xproto.Window, sel xproto.Atom, target xproto.Atom) (string, error) {
	// TimeCurrentTime lets the X server use its own current timestamp.
	cookie := xproto.ConvertSelectionChecked(conn, requestor, sel, target, 0, xproto.TimeCurrentTime)
	if err := cookie.Check(); err != nil {
		return "", fmt.Errorf("ConvertSelection: %w", err)
	}

	data, err := r.waitForSelection(conn, requestor)
	if err != nil {
		return "", err
	}
	if len(data) == 0 {
		// No owner or owner returned nothing: treat as empty selection.
		return "", ErrEmptySelection
	}
	return string(data), nil
}

// waitForSelection waits for the SelectionNotify event and returns the data
// stored in the associated property.
func (r *Reader) waitForSelection(conn *xgb.Conn, requestor xproto.Window) ([]byte, error) {
	deadline := time.Now().Add(readTimeout)
	for {
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("clipboard read timed out after %s", readTimeout)
		}
		ev, xerr := conn.WaitForEvent()
		if xerr != nil {
			return nil, fmt.Errorf("wait for X event: %w", xerr)
		}
		selEv, ok := ev.(xproto.SelectionNotifyEvent)
		if !ok {
			// Not a selection event (e.g. focus change): keep waiting.
			continue
		}
		if selEv.Requestor != requestor {
			// Event for another requestor; ignore.
			continue
		}
		if selEv.Property == 0 {
			// Property == None: the selection has no owner or no data.
			return nil, ErrEmptySelection
		}
		return r.readProperty(conn, requestor, selEv.Property, deadline)
	}
}

// readProperty reads the named property, looping over incremental chunks
// until the owner signals the transfer is complete.
func (r *Reader) readProperty(conn *xgb.Conn, window xproto.Window, prop xproto.Atom, deadline time.Time) ([]byte, error) {
	var chunks []byte
	for {
		reply, err := xproto.GetProperty(conn, false, window, prop, 0, 0, 1<<16).Reply()
		if err != nil {
			return nil, fmt.Errorf("GetProperty: %w", err)
		}
		chunks = append(chunks, reply.Value...)

		// Zero value length ends the transfer (single-shot or final chunk).
		if len(reply.Value) == 0 {
			break
		}
		// BytesAfter == 0 means no more chunks (non-incremental owner).
		if reply.BytesAfter == 0 {
			break
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("incremental clipboard read timed out after %s", readTimeout)
		}
		if len(chunks) > maxDataBytes {
			return nil, fmt.Errorf("clipboard data exceeds %d byte limit", maxDataBytes)
		}
	}
	return chunks, nil
}