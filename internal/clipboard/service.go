// Package clipboard provides native clipboard access without exposing
// platform command construction to the Wails application layer.
package clipboard

import (
	"context"
	"errors"
	"sync"
	"time"
)

// DefaultTimeout bounds one complete read or write, including fallback.
const DefaultTimeout = 2 * time.Second

// Adapter is a platform clipboard backend.
type Adapter interface {
	Read(ctx context.Context) (string, error)
	Write(ctx context.Context, text string) error
}

// Closer is an optional interface that adapters may implement to release
// resources (e.g. a persistent X11 connection) when the service shuts down.
type Closer interface {
	Close()
}

// Service orchestrates adapters in their platform-defined order.
type Service struct {
	adapters []Adapter
	timeout  time.Duration

	ctx       context.Context
	cancel    context.CancelFunc
	closeOnce sync.Once
}

// NewService constructs the platform-native service.
func NewService() *Service {
	runner := OSRunner{}
	return newService(platformAdapters(runner))
}

// NewServiceWithRunner constructs a native service with an injected runner.
// It is useful for deterministic adapter tests and embedders.
func NewServiceWithRunner(runner Runner) *Service {
	if runner == nil {
		runner = OSRunner{}
	}
	return newService(platformAdapters(runner))
}

// NewServiceWithAdapters constructs a service with an explicit adapter order.
func NewServiceWithAdapters(adapters ...Adapter) *Service {
	return newService(adapters)
}

func newService(adapters []Adapter) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{
		adapters: adapters,
		timeout:  DefaultTimeout,
		ctx:      ctx,
		cancel:   cancel,
	}
}

// Close cancels pending operations and releases resources held by adapters
// that implement Closer (e.g. the pure-Go X11 selection owner). Native write
// processes are not killed; detached clipboard owners therefore remain valid
// after application shutdown unless the adapter explicitly releases them.
func (s *Service) Close() {
	if s == nil || s.cancel == nil {
		return
	}
	s.closeOnce.Do(func() {
		s.cancel()
		for _, a := range s.adapters {
			if c, ok := a.(Closer); ok {
				c.Close()
			}
		}
	})
}

// Read returns the first successful adapter result. An empty string is a
// successful result and stops fallback just like any other successful read.
func (s *Service) Read(ctx context.Context) (string, error) {
	opCtx, done := s.operationContext(ctx)
	defer done()
	if err := s.closedContextErr(); err != nil {
		return "", err
	}
	if err := opCtx.Err(); err != nil {
		return "", s.contextError(ctx, err)
	}
	if len(s.adapters) == 0 {
		return "", noToolError(nil)
	}

	var lastErr error
	for _, adapter := range s.adapters {
		if err := opCtx.Err(); err != nil {
			return "", s.contextError(ctx, err)
		}
		text, err := adapter.Read(opCtx)
		if err == nil {
			return text, nil
		}
		lastErr = err
		if !definiteFailure(err) {
			break
		}
	}
	return "", s.operationError(ctx, opCtx, lastErr)
}

// Write tries writers only after definite failures. A timeout or other
// ambiguous outcome is returned immediately to avoid duplicating a write.
func (s *Service) Write(ctx context.Context, text string) error {
	opCtx, done := s.operationContext(ctx)
	defer done()
	if err := s.closedContextErr(); err != nil {
		return err
	}
	if err := opCtx.Err(); err != nil {
		return s.contextError(ctx, err)
	}
	if len(s.adapters) == 0 {
		return noToolError(nil)
	}

	var lastErr error
	for _, adapter := range s.adapters {
		if err := opCtx.Err(); err != nil {
			return s.contextError(ctx, err)
		}
		if err := adapter.Write(opCtx, text); err != nil {
			lastErr = err
			if !definiteFailure(err) {
				break
			}
			continue
		}
		return nil
	}
	return s.operationError(ctx, opCtx, lastErr)
}

// closedContextErr returns the closed error when the service was closed or
// its context is already done; otherwise nil. This prevents executing any
// adapter after the service has been closed (idempotent shutdown path).
func (s *Service) closedContextErr() error {
	if s.ctx != nil && s.ctx.Err() != nil {
		return closedError(s.ctx.Err())
	}
	return nil
}

func (s *Service) operationContext(parent context.Context) (context.Context, func()) {
	if parent == nil {
		parent = context.Background()
	}
	timeout := s.timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	opCtx, cancel := context.WithTimeout(parent, timeout)
	if s.ctx == nil {
		return opCtx, cancel
	}
	stop := context.AfterFunc(s.ctx, cancel)
	return opCtx, func() {
		stop()
		cancel()
	}
}

func (s *Service) operationError(parent context.Context, opCtx context.Context, err error) error {
	if opCtx.Err() != nil {
		return s.contextError(parent, opCtx.Err())
	}
	if err == nil {
		return noToolError(nil)
	}
	return err
}

func (s *Service) contextError(parent context.Context, err error) error {
	if s.ctx != nil && s.ctx.Err() != nil {
		return closedError(s.ctx.Err())
	}
	if errors.Is(err, context.DeadlineExceeded) || (parent != nil && errors.Is(parent.Err(), context.DeadlineExceeded)) {
		return timeoutError(err)
	}
	return closedError(err)
}

func definiteFailure(err error) bool {
	var clipboardErr *Error
	if errors.As(err, &clipboardErr) {
		return clipboardErr.Definite
	}
	// Plain adapter errors are unknown and must not trigger a potentially
	// duplicate write. Command adapters classify process errors explicitly.
	return false
}
