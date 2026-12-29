//go:build linux

package clipboard

import (
	"os"
	"strings"
)

// platformAdapters detects the active graphical session and orders the XDG
// Desktop Portal before command adapters. The portal works on both X11 and
// Wayland without external CLI tools. Command adapters remain as fallbacks
// for when the portal is unavailable.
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
// non-Wayland DISPLAY fallback). On Wayland+XWayland systems DISPLAY is set
// even when XDG_SESSION_TYPE is "wayland", so we do not exclude X11 in that
// case.
func x11Session() bool {
	return os.Getenv("DISPLAY") != "" || strings.EqualFold(os.Getenv("XDG_SESSION_TYPE"), "x11")
}
