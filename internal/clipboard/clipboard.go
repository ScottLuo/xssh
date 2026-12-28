// Package clipboard provides a pure-Go X11 selection (clipboard) reader.
//
// It removes the dependency on external CLI tools (xclip/xsel) on Linux for
// reading the X11 clipboard: it speaks the X selection protocol directly via
// the xgb wire library (no cgo).
//
// The reader first tries the CLIPBOARD selection; if that is empty or
// unowned, it falls back to the PRIMARY selection (primary-selection style
// copy), so paste works even when nothing explicitly "copied" to the
// CLIPBOARD selection happened.
package clipboard

import "errors"

// ErrNoDisplay is returned when no X11 display is available
// (DISPLAY unset / not connectable), i.e. headless or Wayland-only sessions.
var ErrNoDisplay = errors.New("clipboard: no X11 display available")

// ErrEmptySelection is returned when both CLIPBOARD and PRIMARY selections
// contain no text data.
var ErrEmptySelection = errors.New("clipboard: selection is empty")