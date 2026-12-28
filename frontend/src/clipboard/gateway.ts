// gateway.ts — ClipboardGateway: the single clipboard boundary between the
// frontend and the native Wails ReadClipboard/WriteClipboard bindings.
//
// The gateway is the only place that touches the generated bindings. There is
// no `navigator.clipboard` or `execCommand` fallback anywhere in the app:
// every copy/paste goes through the shared gateway so behavior is identical
// across tabs and platforms (spec chapters 05 §5.5.6 and 06 §6.5).
import { ReadClipboard, WriteClipboard } from '../../wailsjs/go/main/App';

/** Stable frontend-visible clipboard error codes (spec §6.5). */
export type ClipboardErrorCode =
    | 'no_tool'
    | 'permission_denied'
    | 'timeout'
    | 'unavailable'
    | 'closed'
    | 'unknown';

/** A clipboard failure carrying a stable code and a human-readable detail. */
export class ClipboardError extends Error {
    readonly code: ClipboardErrorCode;

    constructor(code: ClipboardErrorCode, detail: string) {
        super(`clipboard: ${code}: ${detail}`);
        this.name = 'ClipboardError';
        this.code = code;
    }
}

const CODES: ClipboardErrorCode[] = [
    'no_tool',
    'permission_denied',
    'timeout',
    'unavailable',
    'closed',
    'unknown',
];

/**
 * Convert an unknown rejection value into a typed `ClipboardError`.
 *
 * Wails delivers Go errors as strings formatted `clipboard: <code>: <detail>`
 * (see internal/clipboard/errors.go). When the message carries a known code we
 * reuse it; anything else (or an empty/odd rejection) becomes `unknown`.
 * A rejection is always an error — it never resolves to `""`.
 */
export function toClipboardError(err: unknown): ClipboardError {
    const raw = typeof err === 'string' ? err : err instanceof Error ? err.message : '';
    // Expected shape: "clipboard: <code>: <detail>"
    const m = /^clipboard:\s*([a-z_]+):\s*(.*)$/.exec(raw);
    if (m) {
        const code = m[1] as ClipboardErrorCode;
        if (CODES.includes(code)) {
            return new ClipboardError(code, m[2] || code);
        }
    }
    const detail = raw || (err !== undefined ? String(err) : 'clipboard operation failed');
    return new ClipboardError('unknown', detail);
}

/**
 * The clipboard boundary contract:
 * - `write(text)` resolves once the native write completed; it rejects with a
 *   `ClipboardError` otherwise.
 * - `read()` resolves to the clipboard text; a successfully empty clipboard
 *   resolves to `""` (not an error). Failures reject with a `ClipboardError`.
 */
export interface ClipboardGateway {
    write(text: string): Promise<void>;
    read(): Promise<string>;
}

/** Default production gateway: thin adapter over the generated Wails bindings. */
export class WailsClipboardGateway implements ClipboardGateway {
    async write(text: string): Promise<void> {
        try {
            await WriteClipboard(text);
        } catch (err) {
            throw toClipboardError(err);
        }
    }

    async read(): Promise<string> {
        try {
            const text = await ReadClipboard();
            return typeof text === 'string' ? text : '';
        } catch (err) {
            throw toClipboardError(err);
        }
    }
}

/**
 * The single shared gateway instance used by the whole application.
 * Tests replace the binding module via `vi.mock`, so no injection seam is
 * needed in production code.
 */
export const clipboardGateway: ClipboardGateway = new WailsClipboardGateway();