// Regression tests for the app-wide clipboard status notification
// (frontend/src/clipboard-status.ts).
//
// The notification is a non-blocking, auto-dismissing status line for
// clipboard failures. These tests verify: the typed error message is shown,
// the element is created once and reused, the error class is applied, the
// auto-dismiss timer hides it, and hideClipboardStatus is safe/idempotent.
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { showClipboardStatus, hideClipboardStatus } from './clipboard-status';
import { ClipboardError } from './clipboard/gateway';

/**
 * The status element is a singleton appended to <body>. We locate it by its
 * class rather than a fixed reference so the tests stay coupled to observable
 * DOM state (the notification's visible text/classes), not internals.
 */
function getStatusEl(): HTMLElement | null {
    return document.querySelector('.xssh-clipboard-status');
}

beforeEach(() => {
    // Reset module state and DOM between tests so the singleton starts fresh.
    vi.useRealTimers();
    document.body.innerHTML = '';
    // Remove any element left by a previous test (module keeps a reference).
    hideClipboardStatus();
});

afterEach(() => {
    vi.useRealTimers();
    hideClipboardStatus();
    document.body.innerHTML = '';
});

describe('clipboard status notification', () => {
    it('creates the status element on first use and reuses it afterwards', () => {
        // Arrange / Act: show twice.
        showClipboardStatus(new ClipboardError('no_tool', 'no clipboard tool found'));
        const first = getStatusEl();
        showClipboardStatus(new ClipboardError('timeout', 'native read timed out'));
        const second = getStatusEl();

        // Assert: a single element instance is reused, not duplicated.
        expect(first).not.toBeNull();
        expect(second).toBe(first);
        expect(document.querySelectorAll('.xssh-clipboard-status').length).toBe(1);
    });

    it('displays the typed clipboard error message in the spec §6.5 format', () => {
        // Arrange
        const err = new ClipboardError('permission_denied', 'clipboard access denied');

        // Act
        showClipboardStatus(err);

        // Assert: message matches `clipboard: <code>: <detail>` and is visible.
        const el = getStatusEl();
        expect(el).not.toBeNull();
        expect(el?.textContent).toBe('clipboard: permission_denied: clipboard access denied');
        expect(el?.classList.contains('visible')).toBe(true);
        expect(el?.classList.contains('error')).toBe(true);
    });

    it('normalizes non-ClipboardError throwables into the typed error format', () => {
        // Arrange
        const err = new Error('boom');

        // Act
        showClipboardStatus(err);

        // Assert: unknown errors map to the `unknown` code, never crash.
        const el = getStatusEl();
        expect(el?.textContent).toContain('clipboard: unknown:');
    });

    it('auto-dismisses after the timeout by removing the visible class', () => {
        // Arrange
        vi.useFakeTimers();
        showClipboardStatus(new ClipboardError('closed', 'terminal closed'));
        expect(getStatusEl()?.classList.contains('visible')).toBe(true);

        // Act: advance past the auto-dismiss delay.
        vi.advanceTimersByTime(5000);

        // Assert: the element remains but is no longer visible.
        expect(getStatusEl()?.classList.contains('visible')).toBe(false);
    });

    it('resets the dismiss timer when a new error arrives before the old one fires', () => {
        // Arrange
        vi.useFakeTimers();
        showClipboardStatus(new ClipboardError('unavailable', 'first'));

        // Act: a second error arrives before the first dismiss timer fires.
        vi.advanceTimersByTime(3000);
        showClipboardStatus(new ClipboardError('timeout', 'second'));
        // Advance past the original 4s window (only 1s of the new timer left).
        vi.advanceTimersByTime(1000);

        // Assert: still visible because the timer was reset by the new error.
        expect(getStatusEl()?.classList.contains('visible')).toBe(true);

        // Advance the remainder of the new timer.
        vi.advanceTimersByTime(3000);
        expect(getStatusEl()?.classList.contains('visible')).toBe(false);
    });

    it('hideClipboardStatus removes the visible class and is idempotent', () => {
        // Arrange
        vi.useFakeTimers();
        showClipboardStatus(new ClipboardError('no_tool', 'missing'));
        expect(getStatusEl()?.classList.contains('visible')).toBe(true);

        // Act / Assert: hiding is safe and repeated calls do not throw.
        hideClipboardStatus();
        expect(getStatusEl()?.classList.contains('visible')).toBe(false);
        expect(() => hideClipboardStatus()).not.toThrow();
        // The pending timer must not fire later and throw.
        expect(() => vi.advanceTimersByTime(10000)).not.toThrow();
    });
});