//go:build unit && linux

package clipboard

import (
	"context"
	"errors"
	"testing"

	"github.com/godbus/dbus/v5"
)

func TestPortalAvailable(t *testing.T) {
	tests := []struct {
		name     string
		env      map[string]string
		want     bool
	}{
		{
			name: "DBUS_SESSION_BUS_ADDRESS set",
			env:  map[string]string{"DBUS_SESSION_BUS_ADDRESS": "unix:path=/run/user/1000/bus"},
			want: true,
		},
		{
			name: "XDG_RUNTIME_DIR set",
			env:  map[string]string{"XDG_RUNTIME_DIR": "/run/user/1000"},
			want: true,
		},
		{
			name: "both set",
			env: map[string]string{
				"DBUS_SESSION_BUS_ADDRESS": "unix:path=/run/user/1000/bus",
				"XDG_RUNTIME_DIR":          "/run/user/1000",
			},
			want: true,
		},
		{
			name: "neither set (headless)",
			env:  map[string]string{},
			want: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Clear both env vars first.
			t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
			t.Setenv("XDG_RUNTIME_DIR", "")
			for k, v := range tt.env {
				if v == "" {
					t.Setenv(k, "")
				} else {
					t.Setenv(k, v)
				}
			}
			if got := portalAvailable(); got != tt.want {
				t.Errorf("portalAvailable() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPortalAdapter_Read_NoSessionBus(t *testing.T) {
	// Point DBUS_SESSION_BUS_ADDRESS at a non-existent socket to force
	// ensureConn to fail. This simulates a headless system.
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/dev/null")
	t.Setenv("XDG_RUNTIME_DIR", "")

	p := &portalAdapter{}
	_, err := p.Read(context.Background())
	if err == nil {
		t.Fatal("Read: expected error when no session bus is available")
	}

	// Should be a definite failure (CodeUnavailable) so the Service falls
	// through to the next adapter.
	var clipErr *Error
	if !errors.As(err, &clipErr) {
		t.Fatalf("Read: expected *Error, got %T: %v", err, err)
	}
	if !clipErr.Definite {
		t.Error("Read: expected Definite=true so service tries next adapter")
	}
	if clipErr.Code != CodeUnavailable {
		t.Errorf("Read: Code = %v, want %v", clipErr.Code, CodeUnavailable)
	}
}

func TestPortalAdapter_Write_NoSessionBus(t *testing.T) {
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/dev/null")
	t.Setenv("XDG_RUNTIME_DIR", "")

	p := &portalAdapter{}
	err := p.Write(context.Background(), "hello")
	if err == nil {
		t.Fatal("Write: expected error when no session bus is available")
	}

	var clipErr *Error
	if !errors.As(err, &clipErr) {
		t.Fatalf("Write: expected *Error, got %T: %v", err, err)
	}
	if !clipErr.Definite {
		t.Error("Write: expected Definite=true")
	}
	if clipErr.Code != CodeUnavailable {
		t.Errorf("Write: Code = %v, want %v", clipErr.Code, CodeUnavailable)
	}
}

func TestPortalAdapter_ClassifyError(t *testing.T) {
	p := &portalAdapter{}

	tests := []struct {
		name         string
		err          error
		wantDefinite bool
	}{
		{
			name:         "ServiceUnknown",
			err:          dbus.Error{Name: "org.freedesktop.DBus.Error.ServiceUnknown"},
			wantDefinite: true,
		},
		{
			name:         "NameHasNoOwner",
			err:          dbus.Error{Name: "org.freedesktop.DBus.Error.NameHasNoOwner"},
			wantDefinite: true,
		},
		{
			name:         "UnknownMethod",
			err:          dbus.Error{Name: "org.freedesktop.DBus.Error.UnknownMethod"},
			wantDefinite: true,
		},
		{
			name:         "UnknownInterface",
			err:          dbus.Error{Name: "org.freedesktop.DBus.Error.UnknownInterface"},
			wantDefinite: true,
		},
		{
			name:         "generic dbus error",
			err:          dbus.Error{Name: "org.freedesktop.portal.Error.Internal"},
			wantDefinite: true,
		},
		{
			name:         "non-dbus error",
			err:          errors.New("connection reset"),
			wantDefinite: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Use a non-cancelled context.
			ctx := context.Background()
			err := p.classifyError(ctx, tt.err, "read")
			var clipErr *Error
			if !errors.As(err, &clipErr) {
				t.Fatalf("classifyError: expected *Error, got %T: %v", err, err)
			}
			if clipErr.Definite != tt.wantDefinite {
				t.Errorf("classifyError: Definite = %v, want %v", clipErr.Definite, tt.wantDefinite)
			}
		})
	}
}

func TestPortalAdapter_ClassifyError_ContextDone(t *testing.T) {
	p := &portalAdapter{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Mark context as done before calling classifyError.

	err := p.classifyError(ctx, errors.New("some error"), "read")
	if !errors.Is(err, context.Canceled) {
		t.Errorf("classifyError with cancelled context = %v, want context.Canceled", err)
	}
}
