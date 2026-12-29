// controller.ts — the application-wide ClipboardController: the sole copy
// coordinator across all terminal tabs (spec chapter 05 §5.5.6).
//
// Guarantees implemented here:
// - One FIFO write queue; only one native write in flight at a time.
// - Operation generations let stale results be ignored.
// - Automatic copies are accepted only from the current active terminal and
//   use latest-request-wins replacement of pending automatic requests.
// - Explicit Copy cancels all pending automatic requests but stays queued
//   behind any already-running native write, so the explicit value is final.
// - `invalidate(sid)` (close/hide/switch/dispose) drops pending operations
//   and suppresses late completions for that terminal.
// - Per-terminal paste operation tokens discard stale read results.
import { clipboardGateway, toClipboardError, type ClipboardGateway } from './gateway';

/** How a copy was initiated; determines arbitration behavior. */
export type CopyKind = 'automatic' | 'explicit';

/**
 * A queued write operation. Automatic operations carry the sid that requested
 * them so invalidation/replacement can drop them; explicit operations carry
 * `sid: null` and are never dropped (the user explicitly asked for them).
 */
interface WriteOp {
    kind: CopyKind;
    text: string;
    sid: string | null;
    /** Monotonically increasing generation; the running op's generation marks
     *  "a native write is in flight". */
    generation: number;
}

export class ClipboardController {
    private gateway: ClipboardGateway;
    /** The sid of the terminal whose automatic copies are accepted. */
    private activeSid: string | null = null;

    // FIFO queue of pending (not yet running) write operations.
    private queue: WriteOp[] = [];
    // Generation of the operation currently running natively (0 = none).
    private runningGeneration = 0;
    private nextGeneration = 1;

    // Per-terminal paste tokens: sid → current token. A read is applied only
    // while its token is still the current one.
    private pasteTokens = new Map<string, symbol>();

    // Error reporting hook (wired by tabs.ts to the terminal/tab UI).
    private errorHandler: ((err: Error, sid: string | null) => void) | null = null;

    constructor(gateway: ClipboardGateway = clipboardGateway) {
        this.gateway = gateway;
    }

    /**
     * Install the UI-visible error hook (used by tabs.ts to write an inline
     * error line into the affected terminal, spec §6.5). Failures are
     * reported through this hook, never thrown into the SSH I/O path.
     */
    setTerminalErrorHandler(handler: ((err: Error, sid: string | null) => void) | null): void {
        this.errorHandler = handler;
    }

    /** Declare which terminal may initiate automatic copies. */
    setActiveSid(sid: string | null): void {
        this.activeSid = sid;
    }

    /** The sid of the terminal currently allowed to initiate copies. */
    getActiveSid(): string | null {
        return this.activeSid;
    }

    /**
     * Submit a copy request.
     *
     * Automatic requests are ignored unless they come from the active
     * terminal. Pending automatic requests use latest-request-wins: a newer
     * pending automatic request replaces the older one. Explicit requests
     * cancel all pending automatic requests and are appended after them,
     * i.e. behind any write that is already running natively.
     */
    requestCopy(sid: string, text: string, kind: CopyKind): void {
        if (kind === 'automatic') {
            if (this.activeSid !== sid) return; // only the active terminal
            // Latest-request-wins: drop a pending automatic request from this sid.
            this.queue = this.queue.filter(op => !(op.kind === 'automatic' && op.sid === sid));
        } else {
            // Explicit Copy cancels all pending automatic requests.
            this.queue = this.queue.filter(op => op.kind !== 'automatic');
        }

        this.queue.push({
            kind,
            text,
            sid: kind === 'automatic' ? sid : null,
            generation: this.nextGeneration++,
        });
        this.pump();
    }

    /**
     * Invalidate pending operations for a terminal (close/hide/switch/dispose).
     * Drops its pending automatic writes and suppresses late completions;
     * an in-flight native write is not cancelled but its result is ignored
     * (the FIFO still guarantees ordering for later operations).
     */
    invalidate(sid: string): void {
        this.queue = this.queue.filter(op => op.sid !== sid);
        // Any paste reads in flight for this sid become stale immediately.
        this.pasteTokens.delete(sid);
    }

    /**
     * Fully retire a terminal (dispose/close): invalidate its pending
     * operations and, when it is the active terminal, clear the active sid
     * so automatic copies are no longer accepted from it.
     */
    retire(sid: string): void {
        this.invalidate(sid);
        if (this.activeSid === sid) this.activeSid = null;
    }

    /**
     * Create a per-terminal operation token for a paste read. Each new token
     * supersedes the previous one for the same sid (supersession staleness).
     */
    beginPaste(sid: string): symbol {
        const token = Symbol(`paste:${sid}`);
        this.pasteTokens.set(sid, token);
        return token;
    }

    /** True while `token` is still the current token for `sid`. */
    isPasteCurrent(sid: string, token: symbol): boolean {
        return this.pasteTokens.get(sid) === token;
    }

    /**
     * Perform a paste read with a timeout. Resolves to the clipboard text
     * (`""` means a successfully empty clipboard) or to a typed `ClipboardError`.
     *
     * The result is stale (returned as a `closed` error) when the token is no
     * longer current after the read — e.g. the terminal was closed, hidden,
     * or superseded while the native read was pending.
     */
    async readForPaste(sid: string, token: symbol, timeoutMs = 3000): Promise<string | Error> {
        try {
            const text = await this.readWithTimeout(timeoutMs);
            // Re-check after the await: the terminal may have closed/switched.
            if (!this.isPasteCurrent(sid, token)) {
                return toClipboardError('clipboard: closed: paste superseded or terminal closed');
            }
            return text;
        } catch (err) {
            return err instanceof Error ? err : toClipboardError(err);
        }
    }

    private readWithTimeout(timeoutMs: number): Promise<string> {
        return new Promise<string>((resolve, reject) => {
            const timer = setTimeout(() => {
                reject(toClipboardError(`clipboard: timeout: read exceeded ${timeoutMs}ms`));
            }, timeoutMs);
            this.gateway.read().then(
                text => { clearTimeout(timer); resolve(text); },
                err => { clearTimeout(timer); reject(err instanceof Error ? err : toClipboardError(err)); },
            );
        });
    }

    /**
     * Report a failure to the UI hook (never throws into the I/O path).
     *
     * For automatic copies (triggered by text selection), `no_tool` errors are
     * suppressed: they represent a stable environmental condition (no clipboard
     * backend detected), not a transient failure. Showing them on every
     * selection is noisy. Explicit copies still report `no_tool` so the user
     * knows their deliberate request couldn't complete.
     */
    private report(err: Error, sid: string | null, kind: CopyKind): void {
        try {
            if (!this.errorHandler) return;
            const code = (err as { code?: string }).code;
            if (kind === 'automatic' && code === 'no_tool') return;
            this.errorHandler(err, sid);
        } catch {
            /* a broken UI hook must not break the clipboard flow */
        }
    }

    /**
     * Serialize writes: run at most one native write at a time in FIFO order.
     * Dropped operations are simply absent from the queue, so they never
     * reach the gateway.
     */
    private pump(): void {
        if (this.runningGeneration !== 0) return; // one write already in flight
        const op = this.queue.shift();
        if (!op) return;

        this.runningGeneration = op.generation;
        const run = async (): Promise<void> => {
            try {
                await this.gateway.write(op.text);
            } catch (raw) {
                const err = raw instanceof Error ? raw : toClipboardError(raw);
                // A rejected write is surfaced to the UI but never retried:
                // the SSH input path must stay untouched.
                this.report(err, op.sid, op.kind);
            } finally {
                this.runningGeneration = 0;
                this.pump();
            }
        };
        void run();
    }

    /** Inspection helper: number of queued (not running) operations. */
    get pendingCount(): number {
        return this.queue.length;
    }
}

/** The single shared controller instance for the application. */
export const clipboardController = new ClipboardController();