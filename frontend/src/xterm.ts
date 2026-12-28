// xterm.ts — xterm.js wrapper: terminal creation, I/O wiring, resize, cleanup.
//
// All copy/paste traffic goes through the shared ClipboardController/Gateway
// (see ./clipboard/*). There is no navigator.clipboard/execCommand usage and
// no direct ReadClipboard import here anymore.
import { Terminal } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import { Write, Resize } from '../wailsjs/go/main/App';
import { EventsOn } from '../wailsjs/runtime/runtime';
import type { TerminalSettings } from './settings';
import { clipboardController } from './clipboard/controller';

/**
 * Options for the xterm.js terminal, derived from the user's settings.
 * Only the subset that maps directly to xterm.js constructor options is
 * applied at creation time; live updates are applied via `term.options`.
 */
export type TerminalOptions = Partial<TerminalSettings>;

/** The result of wiring a terminal to a session. */
export interface WiredTerminal {
    /** The xterm.js Terminal instance. */
    term: Terminal;
    /** The FitAddon instance. */
    fit: FitAddon;
    /** Call to tear down all subscriptions, the ResizeObserver, and the terminal. */
    dispose: () => void;
}

/**
 * Create an xterm.js Terminal instance inside the given container,
 * load the FitAddon, and open the terminal.
 *
 * `opts` optionally carries font size and scrollback lines from the user's
 * settings; when omitted, xterm.js defaults (and the defaults mirrored in
 * settings.ts) are used.
 */
export function createTerminal(
    container: HTMLDivElement,
    opts: TerminalOptions = {},
): { term: Terminal; fit: FitAddon } {
    const term = new Terminal({
        cursorBlink: true,
        // Defaults mirror settings.ts so a missing value degrades gracefully.
        fontSize: opts.fontSize ?? 14,
        scrollback: opts.scrollbackLines ?? 1000,
        fontFamily: "'JetBrains Mono', 'Fira Code', monospace",
        theme: {
            background: '#1e1e1e',
            foreground: '#d4d4d4',
            cursor: '#aeafad',
        },
        allowProposedApi: true,
        // Right-click must never replace the current selection; the custom
        // context menu snapshots the selection when it opens.
        rightClickSelectsWord: false,
    });

    const fit = new FitAddon();
    term.loadAddon(fit);
    term.open(container);
    fit.fit();

    return { term, fit };
}

/**
 * Wire up I/O between an xterm.js instance and a Go SSH session.
 *
 * - Keystrokes from the terminal are base64-encoded and sent to Go via App.Write.
 * - Terminal output from Go is received via `ssh:out:<sid>` events and written
 *   to the terminal using requestAnimationFrame coalescing for performance.
 * - When the session closes (`ssh:closed:<sid>`), a marker is written to the terminal.
 * - A ResizeObserver watches the container and propagates resize events to Go.
 *
 * Returns a WiredTerminal with a `dispose()` method that cleans up everything.
 */
export function wireIO(
    term: Terminal,
    fit: FitAddon,
    sessionId: string,
    container: HTMLDivElement,
): WiredTerminal {
    // --- Output from Go (coalesced via rAF) ---
    let pending: string[] = [];
    let flushing = false;
    // Streaming TextDecoder to correctly handle multi-byte UTF-8 sequences
    // that may be split across chunk boundaries.
    const decoder = new TextDecoder('utf-8');

    const unsubOut = EventsOn(`ssh:out:${sessionId}`, (payload: unknown) => {
        const b64 = payload as string;
        const bytes = Uint8Array.from(atob(b64), c => c.charCodeAt(0));
        pending.push(decoder.decode(bytes));

        if (!flushing) {
            flushing = true;
            requestAnimationFrame(() => {
                term.write(pending.join(''));
                pending = [];
                flushing = false;
            });
        }
    });

    // --- Session closed event ---
    let closed = false;
    const unsubClosed = EventsOn(`ssh:closed:${sessionId}`, () => {
        if (closed) return;
        closed = true;
        // Write a dimmed "[session ended]" marker to the terminal.
        term.write('\r\n\x1b[90m[session ended]\x1b[0m\r\n');
    });

    // --- Keystrokes from terminal → Go ---
    const dataSubscription = term.onData((data: string) => {
        // Unicode-safe base64 encoding (handles CJK, emoji, etc.)
        const b64 = btoa(unescape(encodeURIComponent(data)));
        Write(sessionId, b64).catch(() => {
            /* session may already be closed — ignore */
        });
    });

    // --- Auto-copy on selection (standard terminal behavior) ---
    // Mouse selections complete the automatic copy on pointer-up (the
    // selection is final then). Keyboard-driven selection changes use only a
    // short debounce; intermediate onSelectionChange events during a mouse
    // drag update state only (spec §5.5.6).
    const AUTO_COPY_DEBOUNCE_MS = 50;
    let selectionTimer: ReturnType<typeof setTimeout> | null = null;
    let lastSelection = '';
    let lastPointerType = '';

    const ctxTarget = term.element ?? container;

    const clearSelectionTimer = (): void => {
        if (selectionTimer !== null) {
            clearTimeout(selectionTimer);
            selectionTimer = null;
        }
    };

    const flushSelection = (): void => {
        const text = lastSelection;
        lastSelection = '';
        if (text) {
            clipboardController.requestCopy(sessionId, text, 'automatic');
        }
    };

    // Pointer-up finalizes a mouse-driven selection immediately.
    const onPointerUp = (): void => {
        if (lastPointerType === 'mouse') {
            clearSelectionTimer();
            flushSelection();
        }
    };
    ctxTarget.addEventListener('pointerup', onPointerUp);

    const selectionSub = term.onSelectionChange(() => {
        // Track the pointer type so keyboard selections can be detected.
        // (jsdom and real browsers both expose pointerType on PointerEvent;
        // synthetic MouseEvents leave it undefined → treated as keyboard.)
        lastSelection = term.getSelection();
        clearSelectionTimer();
        // Only keyboard-driven selection changes are debounced; mouse
        // selections are completed on pointer-up above.
        if (lastSelection && lastPointerType !== 'mouse') {
            selectionTimer = setTimeout(() => {
                selectionTimer = null;
                flushSelection();
            }, AUTO_COPY_DEBOUNCE_MS);
        }
    });

    // Track the pointer type on the terminal element itself: a `pointerdown`
    // followed by `pointerup` on the same element marks a mouse-driven
    // selection (a selection started by keyboard shift/arrows has no pointer
    // sequence). This works even when the pointer leaves the terminal during
    // a drag, because only the down event needs to be seen.
    //
    // Real pointerdown carries pointerType ('mouse'/'touch'/'pen'); synthetic
    // MouseEvents (used by tests and some automation) leave it undefined, so
    // a MouseEvent instance is also treated as a mouse selection.
    const onPointerDownForType = (e: Event): void => {
        const pType = (e as PointerEvent).pointerType;
        lastPointerType = pType || (e instanceof MouseEvent ? 'mouse' : 'keyboard');
    };
    ctxTarget.addEventListener('pointerdown', onPointerDownForType, true);

    // --- Right-click context menu (Copy / Paste / Clear) ---
    // The native menu is suppressed with preventDefault() and the selection
    // is NEVER replaced or focused before the menu opens (right-click
    // selects nothing since rightClickSelectsWord=false). The selection is
    // snapshotted when the menu opens; Copy uses that snapshot and is
    // disabled when it is empty. Focus is restored after every menu exit
    // path (Copy, Paste, Clear, Escape, outside click, disposal) and only
    // when the terminal is still current/visible.
    //
    // Paste creates a per-terminal operation token, awaits the native read
    // with a timeout via the controller, discards stale/token-mismatched
    // results, distinguishes an empty clipboard from errors, and calls
    // term.paste(text) exactly once on success. term.paste routes through
    // the onData → base64 → App.Write pipeline, the only SSH input path.
    const READ_TIMEOUT_MS = 3000;
    let ctxMenu: HTMLElement | null = null;
    let onDocPointerDown: ((e: Event) => void) | null = null;
    let onDocKeydown: ((e: KeyboardEvent) => void) | null = null;
    /** True once this terminal has been invalidated (dispose). */
    let disposed = false;

    /**
     * Restore focus after a menu exit — only when the terminal is still
     * current (the shared controller tracks the active sid) and not disposed.
     */
    const restoreFocus = (): void => {
        if (disposed) return;
        if (clipboardController.getActiveSid() === sessionId) {
            term.focus();
        }
    };

    const dismissContextMenu = (): void => {
        if (onDocPointerDown) {
            document.removeEventListener('pointerdown', onDocPointerDown);
            onDocPointerDown = null;
        }
        if (onDocKeydown) {
            document.removeEventListener('keydown', onDocKeydown);
            onDocKeydown = null;
        }
        if (ctxMenu && ctxMenu.parentNode) {
            ctxMenu.parentNode.removeChild(ctxMenu);
        }
        ctxMenu = null;
    };

    const makeMenuItem = (label: string, onActivate: () => void, disabled = false): HTMLElement => {
        const item = document.createElement('div');
        item.className = 'xssh-ctx-item';
        if (disabled) {
            item.classList.add('disabled');
            item.setAttribute('aria-disabled', 'true');
        } else {
            item.addEventListener('click', (e: MouseEvent) => {
                e.stopPropagation();
                const wasActive = clipboardController.getActiveSid() === sessionId && !disposed;
                dismissContextMenu();
                onActivate();
                // Restore focus after Copy/Paste/Clear, but only when this
                // terminal is still current and was active when the action ran.
                if (wasActive) restoreFocus();
            });
        }
        item.textContent = label;
        return item;
    };

    /**
     * Paste flow: per-terminal token → native read with timeout → stale
     * discard → empty-vs-error handling → exactly one term.paste → focus in
     * finally when still current.
     */
    const pasteFromClipboard = (): void => {
        const token = clipboardController.beginPaste(sessionId);
        clipboardController.readForPaste(sessionId, token, READ_TIMEOUT_MS)
            .then((result) => {
                if (typeof result !== 'string') {
                    // Error (incl. stale/superseded): visible, no term.paste.
                    if (clipboardController.isPasteCurrent(sessionId, token) && !disposed) {
                        reportClipboardError(result);
                    }
                    return;
                }
                if (result) {
                    // Exactly one paste for a current, non-empty read.
                    term.paste(result);
                }
                // A successful "" means an empty clipboard: no-op, no error.
            })
            .finally(() => {
                restoreFocus();
            });
    };

    /** Surface a clipboard failure in the terminal output (non-blocking). */
    const reportClipboardError = (err: Error): void => {
        try {
            term.write(`\r\n\x1b[31m${err.message}\x1b[0m\r\n`);
        } catch {
            /* terminal may be disposed */
        }
    };

    const showContextMenu = (x: number, y: number): void => {
        dismissContextMenu();

        // Snapshot the selection when the menu opens — Copy always uses it.
        const selection = term.getSelection();

        const menu = document.createElement('div');
        menu.className = 'xssh-ctx-menu';

        // Copy: the snapshot, disabled when the snapshot is empty.
        menu.appendChild(makeMenuItem('Copy', () => {
            if (selection) {
                clipboardController.requestCopy(sessionId, selection, 'explicit');
            }
        }, selection === ''));
        // Paste: token + native read → term.paste → onData → App.Write.
        menu.appendChild(makeMenuItem('Paste', () => {
            pasteFromClipboard();
        }));
        // Clear: reset the visible terminal buffer.
        menu.appendChild(makeMenuItem('Clear', () => {
            term.clear();
        }));

        document.body.appendChild(menu);

        // Position at the cursor, clamped so the menu stays in the viewport.
        const menuW = menu.offsetWidth || 120;
        const menuH = menu.offsetHeight || 90;
        const left = Math.min(x, window.innerWidth - menuW - 2);
        const top = Math.min(y, window.innerHeight - menuH - 2);
        menu.style.left = `${Math.max(0, left)}px`;
        menu.style.top = `${Math.max(0, top)}px`;

        ctxMenu = menu;

        // Dismiss on any outside pointer interaction or Escape; both restore
        // focus when the terminal is still current (spec §5.5.6).
        onDocPointerDown = (e: Event) => {
            if (ctxMenu && !ctxMenu.contains(e.target as Node)) {
                dismissContextMenu();
                restoreFocus();
            }
        };
        onDocKeydown = (e: KeyboardEvent) => {
            if (e.key === 'Escape') {
                dismissContextMenu();
                restoreFocus();
            }
        };
        document.addEventListener('pointerdown', onDocPointerDown, true);
        document.addEventListener('keydown', onDocKeydown, true);
    };

    const onContextMenu = (e: MouseEvent): void => {
        e.preventDefault(); // suppress the native menu
        // NOTE: no term.focus() here — the menu must not steal focus from a
        // selection before it opens.
        showContextMenu(e.clientX, e.clientY);
    };

    ctxTarget.addEventListener('contextmenu', onContextMenu);

    // --- Resize propagation ---
    const resizeObserver = new ResizeObserver(() => {
        try {
            fit.fit();
            Resize(sessionId, term.cols, term.rows).catch(() => {
                /* session may already be closed — ignore */
            });
        } catch {
            /* container may be detached */
        }
    });
    resizeObserver.observe(container);

    // --- Cleanup ---
    const dispose = (): void => {
        // Mark this terminal disposed so no late focus/paste can act on it.
        disposed = true;
        if (selectionTimer !== null) {
            clearTimeout(selectionTimer);
            selectionTimer = null;
        }
        // Invalidate this terminal's pending clipboard operations and drop
        // its paste token so late completions are ignored by the controller
        // (spec §5.5.6: disposal invalidates pending operations).
        clipboardController.retire(sessionId);
        // Remove the context-menu listener and any open menu.
        ctxTarget.removeEventListener('contextmenu', onContextMenu);
        dismissContextMenu();
        unsubOut();
        unsubClosed();
        dataSubscription.dispose();
        selectionSub.dispose();
        resizeObserver.disconnect();
        term.dispose();
    };

    return { term, fit, dispose };
}

/**
 * Create a terminal, wire its I/O to a session, and return everything needed
 * to later tear it down.
 *
 * `opts` optionally carries font size and scrollback lines from the user's
 * settings; they are applied at creation time.
 */
export function createAndWireTerminal(
    container: HTMLDivElement,
    sessionId: string,
    opts: TerminalOptions = {},
): WiredTerminal {
    const { term, fit } = createTerminal(container, opts);
    const wired = wireIO(term, fit, sessionId, container);
    return wired;
}
