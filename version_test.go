//go:build unit

package main

import (
	"testing"
)

func TestGetVersion_Default(t *testing.T) {
	// Arrange: version defaults to "dev" when no LDFLAGS are provided.
	a := &App{}

	// Act
	got := a.GetVersion()

	// Assert
	if got != "dev" {
		t.Errorf("GetVersion() = %q, want %q", got, "dev")
	}
}

func TestGetVersion_Custom(t *testing.T) {
	// Arrange: simulate LDFLAGS injection by overriding the package variable.
	oldVersion := version
	version = "v1.2.3"
	t.Cleanup(func() { version = oldVersion })

	a := &App{}

	// Act
	got := a.GetVersion()

	// Assert
	if got != "v1.2.3" {
		t.Errorf("GetVersion() = %q, want %q", got, "v1.2.3")
	}
}
