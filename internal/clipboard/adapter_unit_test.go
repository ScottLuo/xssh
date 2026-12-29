//go:build unit

package clipboard

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
)

// stubRunner is a fake Runner that returns fixed results/errors per command name.
type stubRunner struct {
	results map[string]Result
	errs    map[string]error
	calls   []Command
}

func (r *stubRunner) Run(_ context.Context, command Command) (Result, error) {
	r.calls = append(r.calls, command)
	if err, ok := r.errs[command.Name]; ok {
		return Result{}, err
	}
	return r.results[command.Name], nil
}

func TestCommandAdapter_Read(t *testing.T) {
	runner := &stubRunner{
		results: map[string]Result{"wl-paste": {Stdout: "clipboard text"}},
	}
	a := &commandAdapter{
		runner: runner,
		read:   Command{Name: "wl-paste", Args: []string{"--no-newline"}},
		write:  Command{Name: "wl-copy"},
	}
	got, err := a.Read(context.Background())
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got != "clipboard text" {
		t.Errorf("Read = %q, want %q", got, "clipboard text")
	}
}

func TestCommandAdapter_Read_ToolMissing(t *testing.T) {
	runner := &stubRunner{
		errs: map[string]error{"wl-paste": exec.ErrNotFound},
	}
	a := &commandAdapter{runner: runner, read: Command{Name: "wl-paste"}}
	_, err := a.Read(context.Background())
	if !errors.Is(err, ErrNoTool) {
		t.Errorf("expected no_tool, got %v", err)
	}
}

func TestCommandAdapter_Write_UsesStdinAndNoKill(t *testing.T) {
	runner := &stubRunner{results: map[string]Result{"wl-copy": {}}}
	a := &commandAdapter{
		runner: runner,
		read:   Command{Name: "wl-paste"},
		write:  Command{Name: "wl-copy"},
	}
	const text = "unicode: héllo 🎉"
	if err := a.Write(context.Background(), text); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("expected 1 runner call, got %d", len(runner.calls))
	}
	got := runner.calls[0]
	// Text must travel via stdin, not arguments.
	if got.Stdin != text {
		t.Errorf("stdin = %q, want %q", got.Stdin, text)
	}
	if !got.NoKillOnTimeout {
		t.Error("writes must set NoKillOnTimeout to preserve clipboard ownership")
	}
}

func TestNewServiceWithRunner_NilRunner(t *testing.T) {
	// A nil runner must fall back to OSRunner without panicking.
	s := NewServiceWithRunner(nil)
	defer s.Close()
	if s == nil {
		t.Fatal("NewServiceWithRunner returned nil")
	}
}

func TestCommandDetail(t *testing.T) {
	tests := []struct {
		name   string
		result Result
		err    error
		want   string
	}{
		{"stderr only", Result{Stderr: "oops\n"}, errors.New("exit status 1"), "exit status 1: oops"},
		{"stdout fallback", Result{Stdout: "warn"}, errors.New("exit status 1"), "exit status 1: warn"},
		{"empty everywhere", Result{}, errors.New("boom"), "boom"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := commandDetail(tt.result, tt.err)
			if got != tt.want {
				t.Errorf("commandDetail = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCommandAdapter_Read_EmptyOutputIsSuccess(t *testing.T) {
	// Empty successful reads stop fallback even when the output is empty.
	runner := &stubRunner{results: map[string]Result{"xclip": {Stdout: strings.TrimSpace("")}}}
	a := &commandAdapter{runner: runner, read: Command{Name: "xclip"}}
	got, err := a.Read(context.Background())
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got != "" {
		t.Errorf("Read = %q, want empty", got)
	}
}
