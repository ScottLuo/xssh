package clipboard

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Command describes one native clipboard invocation. Stdin is used for text
// payloads so clipboard contents never appear in process arguments.
type Command struct {
	Name  string
	Args  []string
	Stdin string

	// NoKillOnTimeout is set for writes. A write process may own the clipboard
	// selection, so a timeout must leave it alone rather than killing it.
	NoKillOnTimeout bool
}

// Result contains captured native output.
type Result struct {
	Stdout string
	Stderr string
}

// Runner is the injectable process boundary used by all adapters.
type Runner interface {
	Run(ctx context.Context, command Command) (Result, error)
}

// OSRunner executes commands with the operating system.
type OSRunner struct{}

// Run captures stdout and stderr through temporary files rather than pipes.
// This is important for detached clipboard owners: a child that inherits a
// pipe would otherwise keep exec.Cmd.Wait blocked after the parent exits.
func (OSRunner) Run(ctx context.Context, command Command) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if command.Name == "" {
		return Result{}, errors.New("clipboard command name is empty")
	}

	stdout, err := newCaptureFile("stdout")
	if err != nil {
		return Result{}, err
	}
	stderr, err := newCaptureFile("stderr")
	if err != nil {
		cleanupErr := stdout.discard()
		return Result{}, errors.Join(err, cleanupErr)
	}

	var cmd *exec.Cmd
	if command.NoKillOnTimeout {
		cmd = exec.Command(command.Name, command.Args...)
	} else {
		cmd = exec.CommandContext(ctx, command.Name, command.Args...)
	}
	cmd.Stdin = strings.NewReader(command.Stdin)
	cmd.Stdout = stdout.file
	cmd.Stderr = stderr.file

	if command.NoKillOnTimeout {
		return runWithoutKilling(ctx, cmd, stdout, stderr)
	}
	return runWithContext(ctx, cmd, stdout, stderr)
}

func runWithContext(ctx context.Context, cmd *exec.Cmd, stdout, stderr *captureFile) (Result, error) {
	waitErr := cmd.Run()
	result, captureErr := finishCaptures(stdout, stderr)
	if ctxErr := ctx.Err(); ctxErr != nil {
		waitErr = ctxErr
	}
	if waitErr != nil {
		return result, errors.Join(waitErr, captureErr)
	}
	if captureErr != nil {
		return result, captureErr
	}
	return result, nil
}

// runWithoutKilling returns on context cancellation without killing the write
// process. The wait goroutine owns capture cleanup and uses a buffered channel,
// so it can finish after the caller has received the timeout.
func runWithoutKilling(ctx context.Context, cmd *exec.Cmd, stdout, stderr *captureFile) (Result, error) {
	if err := cmd.Start(); err != nil {
		cleanupErr := errors.Join(stdout.discard(), stderr.discard())
		return Result{}, errors.Join(err, cleanupErr)
	}

	type waitResult struct {
		result Result
		err    error
	}
	done := make(chan waitResult, 1)
	go func() {
		waitErr := cmd.Wait()
		result, captureErr := finishCaptures(stdout, stderr)
		done <- waitResult{result: result, err: errors.Join(waitErr, captureErr)}
	}()

	select {
	case completed := <-done:
		if ctxErr := ctx.Err(); ctxErr != nil {
			return completed.result, ctxErr
		}
		return completed.result, completed.err
	case <-ctx.Done():
		// Do not kill cmd.Process: it may own the clipboard selection.
		return Result{}, ctx.Err()
	}
}

type captureFile struct {
	file *os.File
	path string
}

func newCaptureFile(kind string) (*captureFile, error) {
	file, err := os.CreateTemp("", "xssh-clipboard-"+kind+"-")
	if err != nil {
		return nil, fmt.Errorf("create clipboard %s capture: %w", kind, err)
	}
	return &captureFile{file: file, path: file.Name()}, nil
}

func (c *captureFile) closeAndRead() (string, error) {
	closeErr := c.file.Close()
	data, readErr := os.ReadFile(c.path)
	removeErr := os.Remove(c.path)
	if errors.Is(removeErr, os.ErrNotExist) {
		removeErr = nil
	}
	return string(data), errors.Join(closeErr, readErr, removeErr)
}

func (c *captureFile) discard() error {
	closeErr := c.file.Close()
	removeErr := os.Remove(c.path)
	if errors.Is(removeErr, os.ErrNotExist) {
		removeErr = nil
	}
	return errors.Join(closeErr, removeErr)
}

func finishCaptures(stdout, stderr *captureFile) (Result, error) {
	out, outErr := stdout.closeAndRead()
	errOut, errErr := stderr.closeAndRead()
	return Result{Stdout: out, Stderr: errOut}, errors.Join(outErr, errErr)
}
