//go:build linux

package clipboard

import (
	"os"
	"strings"
)

// platformAdapters detects the active graphical session and orders Wayland
// before X11. Each writer uses the tool's detached ownership mode.
func platformAdapters(runner Runner) []Adapter {
	var adapters []Adapter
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
			&commandAdapter{
				runner: runner,
				read: Command{
					Name: "xclip",
					Args: []string{"-selection", "clipboard", "-o"},
				},
				write: Command{
					Name: "xclip",
					Args: []string{"-selection", "clipboard", "-silent"},
					// -silent explicitly requests detached ownership.
				},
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

// waylandSession reports whether the XDG session type is Wayland, which is
// authoritative and takes precedence over inherited DISPLAY variables.
func waylandSession() bool {
	return strings.EqualFold(os.Getenv("XDG_SESSION_TYPE"), "wayland")
}

// x11Session reports whether the session is X11 (authoritative XDG type or a
// non-Wayland DISPLAY fallback).
func x11Session() bool {
	if strings.EqualFold(os.Getenv("XDG_SESSION_TYPE"), "wayland") {
		return false
	}
	return os.Getenv("DISPLAY") != "" || strings.EqualFold(os.Getenv("XDG_SESSION_TYPE"), "x11")
}
