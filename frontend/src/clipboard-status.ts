// clipboard-status.ts — a lightweight, non-blocking status notification for
// clipboard failures (spec chapter 06 §6.5).
//
// The notification is a single fixed-position element appended to <body>.
// It auto-dismisses after a short delay and never blocks or interacts with
// the SSH I/O path (term.onData → base64 App.Write stays untouched). Errors
// are also surfaced inline in the affected terminal by the controller hook;
// this element is an additional, app-wide surface so a failure is visible
// even when the terminal itself is not in view.
import { toClipboardError } from './clipboard/gateway';

let statusEl: HTMLElement | null = null;
let dismissTimer: ReturnType<typeof setTimeout> | null = null;

const AUTO_DISMISS_MS = 4000;

/**
 * Show a clipboard error notification using the `clipboard: <code>: <detail>`
 * format. Reuses the typed error model so the code/detail are consistent with
 * the gateway/controller errors. Non-blocking: never throws, never blocks.
 */
export function showClipboardStatus(err: unknown): void {
    const clipboardErr = toClipboardError(err);
    try {
        // Recreate the element if it was never created or has since been
        // detached from the document (e.g. the body was replaced during a
        // test or a hot reload). A detached node would never be visible.
        if (!statusEl || !statusEl.isConnected) {
            statusEl = document.createElement('div');
            statusEl.className = 'xssh-clipboard-status';
            statusEl.setAttribute('role', 'status');
            document.body.appendChild(statusEl);
        }
        statusEl.textContent = clipboardErr.message;
        statusEl.classList.remove('visible');
        statusEl.classList.add('error');
        // Force a reflow so the opacity transition restarts on repeat calls.
        void statusEl.offsetWidth;
        statusEl.classList.add('visible');

        if (dismissTimer !== null) clearTimeout(dismissTimer);
        dismissTimer = setTimeout(() => {
            if (statusEl) statusEl.classList.remove('visible');
            dismissTimer = null;
        }, AUTO_DISMISS_MS);
    } catch {
        /* DOM may be unavailable (e.g. during teardown) — ignore */
    }
}

/** Hide the notification immediately (used during app teardown). */
export function hideClipboardStatus(): void {
    if (dismissTimer !== null) {
        clearTimeout(dismissTimer);
        dismissTimer = null;
    }
    if (statusEl) statusEl.classList.remove('visible');
}