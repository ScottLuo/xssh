// gateway.test.ts — regression tests for the ClipboardGateway boundary:
// the Wails-backed adapter, the typed error model, and the empty-vs-error
// contract (spec chapter 06 §6.5).
import { describe, it, expect, vi, beforeEach } from 'vitest';

let ReadClipboard: ReturnType<typeof vi.fn>;
let WriteClipboard: ReturnType<typeof vi.fn>;

beforeEach(async () => {
    ReadClipboard = vi.fn().mockResolvedValue('');
    WriteClipboard = vi.fn().mockResolvedValue(undefined);
    vi.doMock('../../wailsjs/go/main/App', () => ({ ReadClipboard, WriteClipboard }));
    vi.resetModules();
});

describe('toClipboardError', () => {
    it('parses a known code from a "clipboard: <code>: <detail>" string', async () => {
        const { toClipboardError, ClipboardError } = await import('./gateway');
        const err = toClipboardError('clipboard: no_tool: no clipboard tool installed');
        expect(err).toBeInstanceOf(ClipboardError);
        expect(err.code).toBe('no_tool');
        expect(err.message).toBe('clipboard: no_tool: no clipboard tool installed');
    });

    it('parses every stable code', async () => {
        const { toClipboardError } = await import('./gateway');
        const codes = ['no_tool', 'permission_denied', 'timeout', 'unavailable', 'closed', 'unknown'] as const;
        for (const code of codes) {
            const err = toClipboardError(`clipboard: ${code}: detail-${code}`);
            expect(err.code).toBe(code);
            expect(err.message).toBe(`clipboard: ${code}: detail-${code}`);
        }
    });

    it('maps an unknown/unparseable rejection to the "unknown" code', async () => {
        const { toClipboardError } = await import('./gateway');
        const err = toClipboardError('something went wrong');
        expect(err.code).toBe('unknown');
        expect(err.message).toBe('clipboard: unknown: something went wrong');
    });

    it('maps an Error instance to "unknown" with its message', async () => {
        const { toClipboardError } = await import('./gateway');
        const err = toClipboardError(new Error('boom'));
        expect(err.code).toBe('unknown');
        expect(err.message).toBe('clipboard: unknown: boom');
    });

    it('never resolves to an empty string — always returns an Error', async () => {
        const { toClipboardError } = await import('./gateway');
        const err = toClipboardError('');
        expect(err).toBeInstanceOf(Error);
        expect(err.code).toBe('unknown');
    });

    it('treats an undefined rejection as "unknown"', async () => {
        const { toClipboardError } = await import('./gateway');
        const err = toClipboardError(undefined);
        expect(err.code).toBe('unknown');
    });
});

describe('WailsClipboardGateway.write', () => {
    it('resolves when the native write succeeds', async () => {
        const { clipboardGateway } = await import('./gateway');
        await expect(clipboardGateway.write('hello')).resolves.toBeUndefined();
        expect(WriteClipboard).toHaveBeenCalledWith('hello');
    });

    it('rejects with a typed ClipboardError when the native write is rejected', async () => {
        WriteClipboard.mockRejectedValue('clipboard: permission_denied: denied');
        const { clipboardGateway, ClipboardError } = await import('./gateway');
        await expect(clipboardGateway.write('x')).rejects.toBeInstanceOf(ClipboardError);
    });

    it('passes Unicode text through unchanged (no command-line args)', async () => {
        const { clipboardGateway } = await import('./gateway');
        const unicode = 'héllo 世界 🎉';
        await clipboardGateway.write(unicode);
        expect(WriteClipboard).toHaveBeenCalledWith(unicode);
    });
});

describe('WailsClipboardGateway.read', () => {
    it('resolves to the clipboard text on success', async () => {
        ReadClipboard.mockResolvedValue('copied text');
        const { clipboardGateway } = await import('./gateway');
        await expect(clipboardGateway.read()).resolves.toBe('copied text');
        expect(ReadClipboard).toHaveBeenCalled();
    });

    it('resolves to "" for a successfully empty clipboard (not an error)', async () => {
        ReadClipboard.mockResolvedValue('');
        const { clipboardGateway } = await import('./gateway');
        await expect(clipboardGateway.read()).resolves.toBe('');
    });

    it('rejects with a typed ClipboardError when the native read is rejected', async () => {
        ReadClipboard.mockRejectedValue('clipboard: no_tool: nothing installed');
        const { clipboardGateway, ClipboardError } = await import('./gateway');
        await expect(clipboardGateway.read()).rejects.toBeInstanceOf(ClipboardError);
    });

    it('normalizes a non-string success value to ""', async () => {
        ReadClipboard.mockResolvedValue(undefined);
        const { clipboardGateway } = await import('./gateway');
        await expect(clipboardGateway.read()).resolves.toBe('');
    });
});