// controller.test.ts — regression tests for the application-wide
// ClipboardController: FIFO queue + generations, latest-request-wins
// arbitration for automatic copies, explicit Copy semantics, lifecycle
// invalidation (close/hide/switch/dispose), and per-terminal paste tokens
// (spec chapter 05 §5.5.6).
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { ClipboardController } from './controller';
import { ClipboardError } from './gateway';
import type { ClipboardGateway } from './gateway';

/** A controllable gateway that records writes and lets tests defer them. */
class FakeGateway implements ClipboardGateway {
    writes: Array<{ text: string; resolve: () => void; reject: (e: Error) => void }> = [];
    readText = '';
    readError: Error | null = null;
    /** When set, read() returns a deferred promise the test resolves. */
    deferredRead: ((text: string) => void) | null = null;

    write(text: string): Promise<void> {
        return new Promise<void>((resolve, reject) => {
            this.writes.push({ text, resolve, reject });
        });
    }
    read(): Promise<string> {
        if (this.readError) return Promise.reject(this.readError);
        if (this.deferredRead) {
            return new Promise<string>(res => { this.deferredRead = res; });
        }
        return Promise.resolve(this.readText);
    }
}

let gateway: FakeGateway;
let ctl: ClipboardController;

beforeEach(() => {
    gateway = new FakeGateway();
    ctl = new ClipboardController(gateway);
});

/** Drain the microtask queue so queued writes start/pump. */
const tick = (): Promise<void> => new Promise(r => setTimeout(r, 0));

describe('requestCopy — automatic copies', () => {
    it('is ignored when the sid is not the active terminal', async () => {
        ctl.setActiveSid('active');
        ctl.requestCopy('other', 'text', 'automatic');
        expect(gateway.writes).toHaveLength(0);
    });

    it('is accepted and written when the sid is the active terminal', async () => {
        ctl.setActiveSid('active');
        ctl.requestCopy('active', 'copied', 'automatic');
        await tick();
        expect(gateway.writes).toHaveLength(1);
        expect(gateway.writes[0].text).toBe('copied');
    });

    it('uses latest-request-wins: a newer pending automatic replaces the older', async () => {
        ctl.setActiveSid('active');
        // Defer the first write so it stays "running" while we queue more.
        ctl.requestCopy('active', 'v1', 'automatic');
        await tick(); // v1 is now running (in flight)
        ctl.requestCopy('active', 'v2', 'automatic');
        ctl.requestCopy('active', 'v3', 'automatic');
        // v2 was pending; v3 replaces it. Resolve v1 so v3 can run.
        gateway.writes[0].resolve();
        await tick();
        // Only v1 (running, completed) and v3 (final) reach the gateway; v2 dropped.
        const texts = gateway.writes.map(w => w.text);
        expect(texts).toContain('v1');
        expect(texts).toContain('v3');
        expect(texts).not.toContain('v2');
    });
});

describe('requestCopy — explicit copies', () => {
    it('cancels pending automatic requests but stays behind a running write', async () => {
        ctl.setActiveSid('active');
        // Start a running automatic write (deferred).
        ctl.requestCopy('active', 'auto-running', 'automatic');
        await tick();
        // Queue a pending automatic, then an explicit Copy.
        ctl.requestCopy('active', 'auto-pending', 'automatic');
        ctl.requestCopy(null, 'explicit', 'explicit');
        // The running write completes; the explicit copy must be final.
        gateway.writes[0].resolve();
        await tick();
        const texts = gateway.writes.map(w => w.text);
        expect(texts).toContain('auto-running');
        expect(texts).toContain('explicit');
        // The pending automatic was cancelled by the explicit copy.
        expect(texts).not.toContain('auto-pending');
        // The explicit copy is the last write (final value).
        expect(gateway.writes[gateway.writes.length - 1].text).toBe('explicit');
    });

    it('an explicit copy is written even when no terminal is active', async () => {
        ctl.setActiveSid(null);
        ctl.requestCopy(null, 'manual', 'explicit');
        await tick();
        expect(gateway.writes).toHaveLength(1);
        expect(gateway.writes[0].text).toBe('manual');
    });
});

describe('rejected writes', () => {
    it('a rejected write is reported to the error hook and does not block later writes', async () => {
        const reported: Array<Error> = [];
        ctl.setTerminalErrorHandler(err => { reported.push(err); });
        ctl.setActiveSid('active');
        ctl.requestCopy('active', 'bad', 'automatic');
        await tick();
        gateway.writes[0].reject(new Error('nope'));
        await tick();
        expect(reported).toHaveLength(1);
        // The queue keeps pumping: a following explicit write still runs.
        ctl.requestCopy(null, 'next', 'explicit');
        await tick();
        expect(gateway.writes.map(w => w.text)).toContain('next');
    });

    it('a broken UI error hook does not break the clipboard flow', async () => {
        ctl.setTerminalErrorHandler(() => { throw new Error('UI exploded'); });
        ctl.setActiveSid('active');
        ctl.requestCopy('active', 'x', 'automatic');
        await tick();
        gateway.writes[0].reject(new Error('native fail'));
        await tick();
        // Should not throw; a subsequent write still works.
        ctl.requestCopy(null, 'y', 'explicit');
        await tick();
        expect(gateway.writes.map(w => w.text)).toContain('y');
    });

    it('auto-copy no_tool error is suppressed (not reported)', async () => {
        const handler = vi.fn();
        ctl.setTerminalErrorHandler(handler);
        ctl.setActiveSid('active');
        ctl.requestCopy('active', 'hello', 'automatic');
        await tick();
        gateway.writes[0].reject(new ClipboardError('no_tool'));
        await tick();
        expect(handler).not.toHaveBeenCalled();
    });

    it('explicit no_tool error IS reported', async () => {
        const handler = vi.fn();
        ctl.setTerminalErrorHandler(handler);
        ctl.setActiveSid('active');
        ctl.requestCopy(null, 'hello', 'explicit');
        await tick();
        gateway.writes[0].reject(new ClipboardError('no_tool'));
        await tick();
        expect(handler).toHaveBeenCalledTimes(1);
        const [err, sid] = handler.mock.calls[0];
        expect(err).toBeInstanceOf(ClipboardError);
        expect((err as ClipboardError).code).toBe('no_tool');
        expect(sid).toBeNull();
    });

    it('auto-copy non-no_tool errors ARE reported', async () => {
        const handler = vi.fn();
        ctl.setTerminalErrorHandler(handler);
        ctl.setActiveSid('active');
        ctl.requestCopy('active', 'hello', 'automatic');
        await tick();
        gateway.writes[0].reject(new ClipboardError('timeout'));
        await tick();
        expect(handler).toHaveBeenCalledTimes(1);
    });
});

describe('out-of-order / concurrent promises', () => {
    it('only one native write is in flight at a time (FIFO order preserved)', async () => {
        ctl.setActiveSid('active');
        // Queue three writes synchronously. All are explicit so arbitration
        // does not interfere — this isolates the single-in-flight/FIFO rule.
        ctl.requestCopy(null, 'a', 'explicit');
        ctl.requestCopy(null, 'b', 'explicit');
        ctl.requestCopy(null, 'c', 'explicit');
        // Only the first write reached the gateway (the rest are queued).
        expect(gateway.writes).toHaveLength(1);
        expect(gateway.writes[0].text).toBe('a');
        // Complete 'a' → 'b' becomes the next in flight.
        gateway.writes[0].resolve();
        await tick();
        expect(gateway.writes).toHaveLength(2);
        expect(gateway.writes[1].text).toBe('b');
        // Complete 'b' → 'c' becomes the next in flight.
        gateway.writes[1].resolve();
        await tick();
        expect(gateway.writes).toHaveLength(3);
        expect(gateway.writes[2].text).toBe('c');
        // Final FIFO order.
        expect(gateway.writes.map(w => w.text)).toEqual(['a', 'b', 'c']);
    });
});

describe('lifecycle invalidation', () => {
    it('invalidate(sid) drops pending automatic writes for that sid', async () => {
        ctl.setActiveSid('active');
        ctl.requestCopy('active', 'auto-running', 'automatic');
        await tick(); // running
        ctl.requestCopy('active', 'auto-pending', 'automatic');
        ctl.invalidate('active');
        gateway.writes[0].resolve();
        await tick();
        // Only the running write completed; the pending one was dropped.
        expect(gateway.writes.map(w => w.text)).toEqual(['auto-running']);
    });

    it('retire(sid) clears the active sid so automatic copies are no longer accepted', async () => {
        ctl.setActiveSid('active');
        ctl.retire('active');
        expect(ctl.getActiveSid()).not.toBe('active');
        ctl.requestCopy('active', 'after-retire', 'automatic');
        await tick();
        expect(gateway.writes).toHaveLength(0);
    });

    it('an in-flight write is not cancelled; it still completes after invalidate', async () => {
        ctl.setActiveSid('active');
        ctl.requestCopy('active', 'running', 'automatic');
        await tick();
        ctl.invalidate('active');
        // The in-flight native write is NOT cancelled by invalidate — it
        // still completes and reaches the gateway exactly once.
        gateway.writes[0].resolve();
        await tick();
        expect(gateway.writes).toHaveLength(1);
        expect(gateway.writes[0].text).toBe('running');
    });

});

describe('paste tokens', () => {
    it('beginPaste creates a current token; isPasteCurrent confirms it', async () => {
        const token = ctl.beginPaste('sid');
        expect(ctl.isPasteCurrent('sid', token)).toBe(true);
    });

    it('a new beginPaste supersedes the previous token (stale detection)', () => {
        const t1 = ctl.beginPaste('sid');
        const t2 = ctl.beginPaste('sid');
        expect(ctl.isPasteCurrent('sid', t1)).toBe(false);
        expect(ctl.isPasteCurrent('sid', t2)).toBe(true);
    });

    it('invalidate(sid) removes the token so in-flight reads become stale', async () => {
        const token = ctl.beginPaste('sid');
        ctl.invalidate('sid');
        expect(ctl.isPasteCurrent('sid', token)).toBe(false);
    });

    it('readForPaste returns the clipboard text on success', async () => {
        gateway.readText = 'pasted';
        const token = ctl.beginPaste('sid');
        const result = await ctl.readForPaste('sid', token);
        expect(result).toBe('pasted');
    });

    it('readForPaste returns a typed error when the read fails', async () => {
        gateway.readError = new Error('clipboard: no_tool: none');
        const token = ctl.beginPaste('sid');
        const result = await ctl.readForPaste('sid', token);
        expect(result).toBeInstanceOf(Error);
    });

    it('readForPaste discards a stale result after the token is superseded', async () => {
        // Defer the read so we can supersede the token mid-flight.
        gateway.deferredRead = null;
        const token = ctl.beginPaste('sid');
        // Supersede before awaiting.
        ctl.beginPaste('sid');
        const result = await ctl.readForPaste('sid', token, 50);
        // The token is no longer current → stale/closed error.
        expect(result).toBeInstanceOf(Error);
    });

    it('readForPaste times out when the native read never resolves', async () => {
        vi.useFakeTimers();
        try {
            const token = ctl.beginPaste('sid');
            const promise = ctl.readForPaste('sid', token, 100);
            vi.advanceTimersByTime(150);
            const result = await promise;
            expect(result).toBeInstanceOf(Error);
        } finally {
            vi.useRealTimers();
        }
    });
});

describe('multiple tabs arbitration', () => {
    it('only the active tab can initiate automatic copies', async () => {
        ctl.setActiveSid('tab1');
        ctl.requestCopy('tab1', 'from-tab1', 'automatic');
        ctl.requestCopy('tab2', 'from-tab2', 'automatic');
        await tick();
        const texts = gateway.writes.map(w => w.text);
        expect(texts).toContain('from-tab1');
        expect(texts).not.toContain('from-tab2');
    });

    it('switching the active sid redirects automatic copies to the new tab', async () => {
        ctl.setActiveSid('tab1');
        ctl.requestCopy('tab1', 'old', 'automatic');
        await tick();
        // Let the first (tab1) write complete so the queue can drain.
        gateway.writes[0].resolve();
        await tick();
        ctl.setActiveSid('tab2');
        ctl.requestCopy('tab2', 'new', 'automatic');
        await tick();
        const texts = gateway.writes.map(w => w.text);
        expect(texts).toContain('old');
        expect(texts).toContain('new');
    });
});