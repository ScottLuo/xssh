// xterm.test.ts — regression tests for the terminal I/O wiring and the
// rewritten clipboard subsystem (auto-copy arbitration, context menu,
// paste lifecycle, focus restoration, disposal). Spec chapter 05 §5.5.6.
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import type { Terminal } from '@xterm/xterm';

/** A controllable in-memory event bus to drive Wails event subscriptions. */
function createEventBus() {
    const listeners = new Map<string, Set<(...args: unknown[]) => void>>();
    return {
        on(event: string, cb: (...args: unknown[]) => void): () => void {
            if (!listeners.has(event)) listeners.set(event, new Set());
            listeners.get(event)!.add(cb);
            return () => { listeners.get(event)?.delete(cb); };
        },
        emit(event: string, ...args: unknown[]): void {
            const s = listeners.get(event);
            if (s) for (const cb of s) cb(...args);
        },
    };
}

type Bus = ReturnType<typeof createEventBus>;
/**
 * The fake Terminal type. `selectedText` drives `getSelection()`; `pasted`
 * records `term.paste(text)` calls; `element` is the DOM node listeners
 * attach to; `options` mirrors the real Terminal.options.
 */
type FakeTerm = Terminal & {
    written: string[];
    disposed: boolean;
    dataHandlers: Array<(d: string) => void>;
    selectionHandlers: Array<() => void>;
    emitData: (d: string) => void;
    selectedText: string;
    pasted: string[];
    clearCalls: number;
    focused: boolean;
    element: HTMLElement;
    options: { fontSize: number; scrollback: number; rightClickSelectsWord: boolean };
};

function getRo(): Array<{ observed: Element | null; connected: boolean; trigger: () => void }> {
    return (globalThis as unknown as Record<string, unknown>).__roInstances as never;
}

function flushRaf(): void {
    (globalThis as unknown as Record<string, unknown>).__flushRaf();
}

let bus: Bus;
let Write: ReturnType<typeof vi.fn>;
let Resize: ReturnType<typeof vi.fn>;
let ReadClipboard: ReturnType<typeof vi.fn>;
let WriteClipboard: ReturnType<typeof vi.fn>;

beforeEach(async () => {
    bus = createEventBus();
    vi.doMock('../wailsjs/runtime/runtime', () => ({ EventsOn: bus.on }));
    Write = vi.fn().mockResolvedValue(undefined);
    Resize = vi.fn().mockResolvedValue(undefined);
    ReadClipboard = vi.fn().mockResolvedValue('');
    WriteClipboard = vi.fn().mockResolvedValue(undefined);
    vi.doMock('../wailsjs/go/main/App', () => ({
        Write, Resize, ReadClipboard, WriteClipboard,
    }));
    vi.resetModules();
    // Clear the global ResizeObserver instance list for isolation.
    (globalThis as unknown as Record<string, unknown>).__roInstances = [];
    // Reset the shared controller's state between tests.
    const { clipboardController } = await import('./clipboard/controller');
    clipboardController.setActiveSid(null);
});

/** Returns the most recently created fake Terminal. */
const lastTerm = (): FakeTerm => {
    const instances = ((globalThis as unknown as Record<string, unknown>)
        .__xtermInstances as unknown as Array<FakeTerm>);
    return instances[instances.length - 1];
};

describe('createTerminal', () => {
    it('creates and opens a terminal and loads the fit addon', async () => {
        const { createTerminal } = await import('./xterm');
        const container = document.createElement('div');
        const { term, fit } = createTerminal(container);
        expect(term).toBeDefined();
        expect(fit).toBeDefined();
        // The fake terminal records open() being called.
        const fake = term as FakeTerm;
        expect((fake as unknown as { openCalls: number }).openCalls).toBe(1);
        // Right-click must never replace the current selection.
        expect(fake.options.rightClickSelectsWord).toBe(false);
    });
});

describe('wireIO / createAndWireTerminal', () => {
    it('sends Unicode-safe base64 keystrokes to App.Write', async () => {
        const { createAndWireTerminal } = await import('./xterm');
        const container = document.createElement('div');
        const wired = createAndWireTerminal(container, 'sid-1');
        const term = wired.term as FakeTerm;
        term.emitData('A');
        expect(Write).toHaveBeenCalledWith(
            'sid-1',
            btoa(unescape(encodeURIComponent('A'))),
        );
    });

    it('writes coalesced base64 output to the terminal after rAF flush', async () => {
        const { createAndWireTerminal } = await import('./xterm');
        const container = document.createElement('div');
        const wired = createAndWireTerminal(container, 'sid-2');
        const term = wired.term as FakeTerm;
        const msg = 'hello';
        bus.emit('ssh:out:sid-2', btoa(unescape(encodeURIComponent(msg))));
        // Nothing written yet before the rAF flush.
        expect(term.written.length).toBe(0);
        flushRaf();
        expect(term.written.length).toBe(1);
        expect(term.written[0]).toBe(msg);
    });

    it('coalesces multiple output events into a single write', async () => {
        const { createAndWireTerminal } = await import('./xterm');
        const container = document.createElement('div');
        const wired = createAndWireTerminal(container, 'sid-3');
        const term = wired.term as FakeTerm;
        bus.emit('ssh:out:sid-3', btoa('a'));
        bus.emit('ssh:out:sid-3', btoa('b'));
        bus.emit('ssh:out:sid-3', btoa('c'));
        flushRaf();
        expect(term.written.length).toBe(1);
        expect(term.written[0]).toBe('abc');
    });

    it('writes a session-ended marker when ssh:closed fires', async () => {
        const { createAndWireTerminal } = await import('./xterm');
        const container = document.createElement('div');
        const wired = createAndWireTerminal(container, 'sid-4');
        const term = wired.term as FakeTerm;
        bus.emit('ssh:closed:sid-4');
        expect(term.written.length).toBe(1);
        expect(term.written[0]).toContain('[session ended]');
        // A second close event should not write again.
        bus.emit('ssh:closed:sid-4');
        expect(term.written.length).toBe(1);
    });

    it('propagates resize to App.Resize and observes the container', async () => {
        const { createAndWireTerminal } = await import('./xterm');
        const container = document.createElement('div');
        createAndWireTerminal(container, 'sid-5');
        const ro = getRo()[0];
        expect(ro.observed).toBe(container);
        ro.trigger();
        expect(Resize).toHaveBeenCalledWith('sid-5', 80, 24);
    });

    it('dispose() tears down subscriptions, the observer, and the terminal', async () => {
        const { createAndWireTerminal } = await import('./xterm');
        const container = document.createElement('div');
        const wired = createAndWireTerminal(container, 'sid-6');
        const term = wired.term as FakeTerm;
        const ro = getRo()[0];
        const handlersBefore = term.dataHandlers.length;

        wired.dispose();

        expect(term.disposed).toBe(true);
        expect(ro.connected).toBe(false);
        expect(term.dataHandlers.length).toBeLessThan(handlersBefore);
        // After dispose, output events should no longer write to the terminal.
        bus.emit('ssh:out:sid-6', btoa('x'));
        flushRaf();
        expect(term.written.length).toBe(0);
    });
});

describe('wireIO — auto-copy on selection (pointer-up / keyboard debounce)', () => {
    /** Fire a pointerdown followed by pointerup on the terminal element. */
    const mouseSelect = (term: FakeTerm, text: string): void => {
        const target = term.element;
        term.selectedText = text;
        term.selectionHandlers[0]();
        target.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true }));
        target.dispatchEvent(new MouseEvent('pointerup', { bubbles: true }));
    };

    it('mouse selection copies the final selection on pointer-up (no intermediate writes)', async () => {
        vi.useFakeTimers();
        try {
            const { createAndWireTerminal } = await import('./xterm');
            const { clipboardController } = await import('./clipboard/controller');
            clipboardController.setActiveSid('sid-copy-1');
            const container = document.createElement('div');
            createAndWireTerminal(container, 'sid-copy-1');
            const term = lastTerm();

            // Intermediate drag changes: state only — no native write yet.
            term.selectedText = 'line1';
            term.selectionHandlers[0]();
            term.selectedText = 'line1\nline2';
            term.selectionHandlers[0]();
            expect(WriteClipboard).not.toHaveBeenCalled();

            // Pointer-up finalizes: exactly one automatic write with the full selection.
            mouseSelect(term, 'line1\nline2\nline3');
            expect(WriteClipboard).toHaveBeenCalledTimes(1);
            expect(WriteClipboard).toHaveBeenCalledWith('line1\nline2\nline3');
        } finally {
            vi.useRealTimers();
        }
    });

    it('keyboard selection change is debounced and copies the latest selection', async () => {
        vi.useFakeTimers();
        try {
            const { createAndWireTerminal } = await import('./xterm');
            const { clipboardController } = await import('./clipboard/controller');
            clipboardController.setActiveSid('sid-copy-2');
            const container = document.createElement('div');
            createAndWireTerminal(container, 'sid-copy-2');
            const term = lastTerm();

            // Keyboard selection: no pointer sequence, so a short debounce applies.
            term.selectedText = 'kbd';
            term.selectionHandlers[0]();
            expect(WriteClipboard).not.toHaveBeenCalled();

            vi.advanceTimersByTime(100);
            // Latest-request-wins: exactly one automatic write after debounce.
            expect(WriteClipboard).toHaveBeenCalledTimes(1);
            expect(WriteClipboard).toHaveBeenCalledWith('kbd');
        } finally {
            vi.useRealTimers();
        }
    });

    it('a cleared selection is not copied', async () => {
        vi.useFakeTimers();
        try {
            const { createAndWireTerminal } = await import('./xterm');
            const { clipboardController } = await import('./clipboard/controller');
            clipboardController.setActiveSid('sid-copy-3');
            const container = document.createElement('div');
            createAndWireTerminal(container, 'sid-copy-3');
            const term = lastTerm();
            const target = term.element;

            // A drag that ends with an empty selection: intermediate change
            // sets state, pointer-up with empty selection must not write.
            term.selectedText = 'partial';
            term.selectionHandlers[0]();
            term.selectedText = '';
            term.selectionHandlers[0]();
            target.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true }));
            target.dispatchEvent(new MouseEvent('pointerup', { bubbles: true }));
            expect(WriteClipboard).not.toHaveBeenCalled();
        } finally {
            vi.useRealTimers();
        }
    });

    it('copies from a non-active terminal are rejected by the controller', async () => {
        const { createAndWireTerminal } = await import('./xterm');
        const { clipboardController } = await import('./clipboard/controller');
        clipboardController.setActiveSid('other-sid');
        const container = document.createElement('div');
        createAndWireTerminal(container, 'sid-copy-4');
        const term = lastTerm();

        mouseSelect(term, 'text');
        expect(WriteClipboard).not.toHaveBeenCalled();
    });
});

describe('wireIO — right-click context menu (Copy / Paste / Clear)', () => {
    /** Dispatch a `contextmenu` event on the terminal element. */
    const rightClick = (term: FakeTerm): void => {
        term.element.dispatchEvent(new MouseEvent('contextmenu', {
            clientX: 120,
            clientY: 80,
            bubbles: true,
            cancelable: true,
        }));
    };

    const menuItem = (label: string): HTMLElement | null =>
        Array.from(document.querySelectorAll('.xssh-ctx-item'))
            .find(el => el.textContent === label) ?? null;

    const menuInDom = (): boolean => document.querySelector('.xssh-ctx-menu') !== null;

    /** Remove any menu left open so tests are isolated. */
    const dismissAllMenus = (): void => {
        document.querySelectorAll('.xssh-ctx-menu').forEach(m => m.remove());
    };

    afterEach(() => {
        // Remove any menu DOM node so document-wide queries in the next test
        // don't pick up stale items.
        dismissAllMenus();
    });

    it('right-click shows a menu with Copy/Paste/Clear, prevents the default, and does NOT focus', async () => {
        const { createAndWireTerminal } = await import('./xterm');
        const container = document.createElement('div');
        createAndWireTerminal(container, 'sid-ctx-1');
        const term = lastTerm();
        const e = new MouseEvent('contextmenu', {
            clientX: 120,
            clientY: 80,
            bubbles: true,
            cancelable: true,
        });
        const spy = vi.spyOn(e, 'preventDefault');
        term.element.dispatchEvent(e);

        expect(menuInDom()).toBe(true);
        expect(menuItem('Copy')).not.toBeNull();
        expect(menuItem('Paste')).not.toBeNull();
        expect(menuItem('Clear')).not.toBeNull();
        // Native menu suppressed, but the terminal must NOT be focused before
        // the menu opens (focus would replace the selection).
        expect(spy).toHaveBeenCalled();
        expect(term.focused).toBe(false);
    });

    it('Copy is disabled when the selection snapshot is empty', async () => {
        const { createAndWireTerminal } = await import('./xterm');
        const { clipboardController } = await import('./clipboard/controller');
        clipboardController.setActiveSid('sid-ctx-2');
        const container = document.createElement('div');
        createAndWireTerminal(container, 'sid-ctx-2');
        const term = lastTerm();
        rightClick(term);

        const copy = menuItem('Copy')!;
        expect(copy.classList.contains('disabled')).toBe(true);
        expect(copy.getAttribute('aria-disabled')).toBe('true');

        copy.click();
        // No automatic/explicit copy was queued for the empty snapshot.
        expect(clipboardController.pendingCount).toBe(0);
    });

    it('Copy uses the selection snapshot taken when the menu opened', async () => {
        const { createAndWireTerminal } = await import('./xterm');
        const { clipboardController } = await import('./clipboard/controller');
        clipboardController.setActiveSid('sid-ctx-3');
        const container = document.createElement('div');
        createAndWireTerminal(container, 'sid-ctx-3');
        const term = lastTerm();
        term.selectedText = 'snapshotted';
        rightClick(term);

        // Change the live selection after the menu opened (right-click must
        // not replace it, but a stale read must never reach the clipboard).
        term.selectedText = 'changed';

        // The menu's Copy routes to the shared singleton controller, whose
        // native write is the WriteClipboard binding — observe that directly.
        menuItem('Copy')!.click();
        await new Promise(r => setTimeout(r, 0));
        // The explicit copy carries the snapshot, not the current selection.
        expect(WriteClipboard).toHaveBeenCalledWith('snapshotted');
        expect(WriteClipboard).not.toHaveBeenCalledWith('changed');
    });

    it('Copy is enabled when the selection snapshot is non-empty', async () => {
        const { createAndWireTerminal } = await import('./xterm');
        const container = document.createElement('div');
        createAndWireTerminal(container, 'sid-ctx-3b');
        const term = lastTerm();
        term.selectedText = 'abc';
        rightClick(term);

        const copy = menuItem('Copy')!;
        expect(copy.classList.contains('disabled')).toBe(false);
    });

    it('Paste routes clipboard text through term.paste to App.Write (end-to-end)', async () => {
        const { createAndWireTerminal } = await import('./xterm');
        const container = document.createElement('div');
        createAndWireTerminal(container, 'sid-ctx-4');
        const term = lastTerm();
        ReadClipboard.mockResolvedValue('ls -la');
        rightClick(term);

        const writeCallsBefore = Write.mock.calls.length;
        menuItem('Paste')!.click();
        await new Promise(r => setTimeout(r, 10)); // let the read chain complete

        expect(ReadClipboard).toHaveBeenCalledTimes(1);
        // Exactly one term.paste call.
        expect(term.pasted).toHaveLength(1);
        expect(term.pasted[0]).toBe('ls -la');
        // The pasted text reached the Go backend via App.Write as base64.
        const base64 = btoa(unescape(encodeURIComponent('ls -la')));
        expect(Write).toHaveBeenCalledTimes(writeCallsBefore + 1);
        expect(Write).toHaveBeenLastCalledWith('sid-ctx-4', base64);
    });

    it('Paste with an empty clipboard is a no-op (no term.paste, no Write, no error)', async () => {
        const { createAndWireTerminal } = await import('./xterm');
        const container = document.createElement('div');
        createAndWireTerminal(container, 'sid-ctx-5');
        const term = lastTerm();
        ReadClipboard.mockResolvedValue('');
        rightClick(term);

        const writeCallsBefore = Write.mock.calls.length;
        const writtenBefore = term.written.length;
        menuItem('Paste')!.click();
        await new Promise(r => setTimeout(r, 10));

        expect(term.pasted).toHaveLength(0);
        expect(Write).toHaveBeenCalledTimes(writeCallsBefore);
        // A successful empty clipboard must not surface an error line.
        expect(term.written.length).toBe(writtenBefore);
    });

    it('Paste with a rejected native read shows a visible clipboard: error and no term.paste', async () => {
        const { createAndWireTerminal } = await import('./xterm');
        const container = document.createElement('div');
        createAndWireTerminal(container, 'sid-ctx-6');
        const term = lastTerm();
        ReadClipboard.mockRejectedValue('clipboard: no_tool: no clipboard tool installed');
        rightClick(term);

        const writeCallsBefore = Write.mock.calls.length;
        menuItem('Paste')!.click();
        await new Promise(r => setTimeout(r, 10));

        expect(term.pasted).toHaveLength(0);
        expect(Write).toHaveBeenCalledTimes(writeCallsBefore);
        // The typed error is surfaced in the terminal (spec §6.5 format).
        const all = term.written.join('');
        expect(all).toContain('clipboard: no_tool');
    });

    it('Clear calls term.clear()', async () => {
        const { createAndWireTerminal } = await import('./xterm');
        const container = document.createElement('div');
        createAndWireTerminal(container, 'sid-ctx-7');
        const term = lastTerm();
        rightClick(term);

        expect(term.clearCalls).toBe(0);
        menuItem('Clear')!.click();
        expect(term.clearCalls).toBe(1);
    });

    it('Escape dismisses the menu and restores focus for the active terminal', async () => {
        const { createAndWireTerminal } = await import('./xterm');
        const { clipboardController } = await import('./clipboard/controller');
        clipboardController.setActiveSid('sid-ctx-8');
        const container = document.createElement('div');
        createAndWireTerminal(container, 'sid-ctx-8');
        const term = lastTerm();
        rightClick(term);
        expect(menuInDom()).toBe(true);

        document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
        expect(menuInDom()).toBe(false);
        // Focus restored because this terminal is still the active sid.
        expect(term.focused).toBe(true);
    });

    it('clicking outside the menu dismisses it and restores focus when current', async () => {
        const { createAndWireTerminal } = await import('./xterm');
        const { clipboardController } = await import('./clipboard/controller');
        clipboardController.setActiveSid('sid-ctx-9');
        const container = document.createElement('div');
        createAndWireTerminal(container, 'sid-ctx-9');
        const term = lastTerm();
        rightClick(term);
        expect(menuInDom()).toBe(true);

        // A pointerdown outside the menu (jsdom has no PointerEvent; the
        // handler only reads e.target).
        document.body.dispatchEvent(
            new MouseEvent('pointerdown', { bubbles: true, cancelable: true }),
        );
        expect(menuInDom()).toBe(false);
        expect(term.focused).toBe(true);
    });

    it('Copy restores focus after the menu closes', async () => {
        const { createAndWireTerminal } = await import('./xterm');
        const { clipboardController } = await import('./clipboard/controller');
        clipboardController.setActiveSid('sid-ctx-10');
        const container = document.createElement('div');
        createAndWireTerminal(container, 'sid-ctx-10');
        const term = lastTerm();
        term.selectedText = 'sel';
        rightClick(term);

        menuItem('Copy')!.click();
        expect(menuInDom()).toBe(false);
        expect(term.focused).toBe(true);
    });

    it('does NOT restore focus for a terminal that is no longer active', async () => {
        const { createAndWireTerminal } = await import('./xterm');
        const { clipboardController } = await import('./clipboard/controller');
        clipboardController.setActiveSid('other');
        const container = document.createElement('div');
        createAndWireTerminal(container, 'sid-ctx-11');
        const term = lastTerm();
        rightClick(term);

        document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
        expect(menuInDom()).toBe(false);
        // This terminal is not the active sid → focus must not be forced.
        expect(term.focused).toBe(false);
    });

    it('dispose() invalidates pending operations and a later right-click does nothing', async () => {
        const { createAndWireTerminal } = await import('./xterm');
        const { clipboardController } = await import('./clipboard/controller');
        clipboardController.setActiveSid('sid-ctx-12');
        const container = document.createElement('div');
        const wired = createAndWireTerminal(container, 'sid-ctx-12');
        const term = lastTerm();

        rightClick(term);
        expect(menuInDom()).toBe(true);

        wired.dispose();
        // Disposal retired the terminal: the active sid was cleared and any
        // pending automatic copies were dropped.
        expect(clipboardController.getActiveSid()).not.toBe('sid-ctx-12');

        // A second right-click after dispose: no menu appears.
        term.focused = false;
        rightClick(term);
        expect(menuInDom()).toBe(false);
        expect(term.focused).toBe(false);
    });

    it('stale paste result is discarded after dispose (no term.paste)', async () => {
        const { createAndWireTerminal } = await import('./xterm');
        const container = document.createElement('div');
        const wired = createAndWireTerminal(container, 'sid-ctx-13');
        const term = lastTerm();
        // A slow native read that resolves after dispose.
        let resolveRead: (v: string) => void = () => undefined;
        ReadClipboard.mockImplementation(() => new Promise<string>(res => { resolveRead = res; }));

        rightClick(term);
        menuItem('Paste')!.click();
        await new Promise(r => setTimeout(r, 0));
        wired.dispose();
        resolveRead('late text');
        await new Promise(r => setTimeout(r, 10));

        // The stale result must never reach term.paste.
        expect(term.pasted).toHaveLength(0);
    });

    it('keyboard paste regression: term.emitData still writes base64 to App.Write', async () => {
        const { createAndWireTerminal } = await import('./xterm');
        const container = document.createElement('div');
        createAndWireTerminal(container, 'sid-ctx-14');
        const term = lastTerm();
        const writeCallsBefore = Write.mock.calls.length;

        term.emitData('X');

        expect(Write).toHaveBeenCalledTimes(writeCallsBefore + 1);
        expect(Write).toHaveBeenLastCalledWith('sid-ctx-14', btoa('X'));
    });
});