package clipboard

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
)

// commandAdapter implements an Adapter using one reader and one writer command.
type commandAdapter struct {
	runner Runner
	read   Command
	write  Command
}

func (a *commandAdapter) Read(ctx context.Context) (string, error) {
	result, err := a.runner.Run(ctx, a.read)
	if err != nil {
		return "", commandError(ctx, result, err)
	}
	return result.Stdout, nil
}

func (a *commandAdapter) Write(ctx context.Context, text string) error {
	command := a.write
	command.Stdin = text
	command.NoKillOnTimeout = true
	result, err := a.runner.Run(ctx, command)
	if err != nil {
		return commandError(ctx, result, err)
	}
	return nil
}

func commandError(ctx context.Context, result Result, err error) error {
	if err == nil {
		return nil
	}
	var clipboardErr *Error
	if errors.As(err, &clipboardErr) {
		return err
	}
	if ctx != nil && ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return timeoutError(ctx.Err())
		}
		return closedError(ctx.Err())
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return timeoutError(err)
	}
	if errors.Is(err, context.Canceled) {
		return closedError(err)
	}

	detail := commandDetail(result, err)
	switch {
	case errors.Is(err, exec.ErrNotFound), errors.Is(err, os.ErrNotExist):
		return noToolError(err)
	case errors.Is(err, os.ErrPermission), strings.Contains(strings.ToLower(detail), "permission denied"):
		return newError(CodePermissionDenied, detail, true, err)
	case isExitError(err):
		// A process that ran and exited with an error is a definite execution
		// failure, so the service may try the next suitable adapter.
		return newError(CodeUnknown, detail, true, err)
	default:
		// Failure to start is also definite; it does not leave an ambiguous
		// write behind. Keep the native detail for the frontend.
		return newError(CodeUnknown, detail, true, err)
	}
}

func isExitError(err error) bool {
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr)
}

func commandDetail(result Result, err error) string {
	detail := strings.TrimSpace(result.Stderr)
	if detail == "" {
		detail = strings.TrimSpace(result.Stdout)
	}
	if detail == "" {
		return err.Error()
	}
	if err.Error() == "" {
		return detail
	}
	return err.Error() + ": " + detail
}
