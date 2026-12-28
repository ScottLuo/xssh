package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestToolExists verifies toolExists returns true for known binaries
// and false for a non-existent one.
func TestToolExists(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected bool
	}{
		{"existing binary", "sh", true},
		{"non-existent binary", "nonexistent-binary-xyz-12345", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := toolExists(tt.input); got != tt.expected {
				t.Errorf("toolExists(%q) = %v, want %v", tt.input, got, tt.expected)
			}
		})
	}
}

// TestApp_ReadClipboard_NoTool verifies ReadClipboard returns an error when no
// clipboard tool is available (Linux with empty PATH and no DISPLAY, so the
// pure-Go X11 reader path is skipped).
func TestApp_ReadClipboard_NoTool(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skipf("platform-specific test, skipping on %s", runtime.GOOS)
	}

	a := newTestApp(t)

	// Set PATH to a directory that contains no clipboard tools.
	emptyDir := t.TempDir()
	t.Setenv("PATH", emptyDir)

	// Clear DISPLAY so the pure-Go X11 reader is not attempted; this keeps
	// the test hermetic on machines that have a live X server.
	t.Setenv("DISPLAY", "")

	_, err := a.ReadClipboard()
	if err == nil {
		t.Fatal("expected error when no clipboard tool found, got nil")
	}
}

// TestApp_ReadClipboard_LinuxXclip verifies ReadClipboard invokes a clipboard
// tool and returns its output (Linux). A fake xclip script is placed in a
// controlled PATH so the test is self-contained.
func TestApp_ReadClipboard_LinuxXclip(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skipf("Linux-only test, skipping on %s", runtime.GOOS)
	}

	a := newTestApp(t)

	// Create a fake xclip tool in an isolated directory.
	toolDir := t.TempDir()
	script := "#!/bin/sh\necho 'clipboard-test-value'"
	xclipPath := filepath.Join(toolDir, "xclip")
	if err := os.WriteFile(xclipPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake xclip: %v", err)
	}

	// Set PATH to ONLY the toolDir so that:
	//   - toolExists("wl-paste") → false (not in toolDir)
	//   - toolExists("xclip")   → true  (our fake is in toolDir)
	// Also clear DISPLAY so the pure-Go X11 reader is not attempted,
	// keeping this test hermetic on machines with a live X server.
	t.Setenv("PATH", toolDir)
	t.Setenv("DISPLAY", "")

	text, err := a.ReadClipboard()
	if err != nil {
		t.Fatalf("ReadClipboard: %v", err)
	}
	// The fake xclip script uses echo which adds a trailing newline.
	if text != "clipboard-test-value\n" && text != "clipboard-test-value" {
		t.Errorf("expected 'clipboard-test-value', got %q", text)
	}
}