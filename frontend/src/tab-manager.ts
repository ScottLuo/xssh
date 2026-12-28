// tab-manager.ts — TabManager: per-host tab bar + terminal area lifecycle.
//
// - openTab: calls App.OpenTab, creates an xterm.js instance, renders the tab.
// - closeTab: disposes the terminal, calls App.CloseTab, removes the tab DOM.
// - setActiveHost: switches the visible host; remembers last active tab per host.
// - switchTab: hides all terminals except the target, calls fit + focus.
//
// Clipboard lifecycle: the shared ClipboardController only accepts automatic
// copies from the active terminal. closeTab retires the closed sid, and
// switchTab invalidates the previously active sid, so late completions can
// never update the UI or start another operation (spec §5.5.6).
import { OpenTab, CloseTab } from '../wailsjs/go/main/App';
import { EventsOn } from '../wailsjs/runtime/runtime';
import { createAndWireTerminal, type WiredTerminal } from './xterm';
import { clipboardController } from './clipboard/controller';
import { showClipboardStatus } from './clipboard-status';
import type { TerminalSettings } from './settings';
import type { Host, TabEntry, TabsChangedPayload } from './types';
import { TABS_CHANGED_EVENT } from './types';
import { genErrorId, renderConnectionError, errorTabLabel } from './error-tab';
import { shortName, createTabEl, editTabName } from './tab-dom';

/**
 * TabManager manages the lifecycle of SSH terminal tabs, scoped per host.
 */
export class TabManager {
    private tabs = new Map<string, TabEntry>();
    private terminals = new Map<string, WiredTerminal>();
    private containers = new Map<string, HTMLDivElement>();
    private closedUnsubs = new Map<string, () => void>();
    private tabEls = new Map<string, HTMLElement>();
    /** IDs of tabs that represent a connection error (no real Go session). */
    private errorTabs = new Set<string>();
    /** hostID → last active tab sid for that host. */
    private lastActivePerHost = new Map<string, string>();
    /** hostID → monotonically increasing counter for tab numbering. */
    private tabCounter = new Map<string, number>();
    /** sid of the tab currently being dragged (for drag-and-drop reorder). */
    private draggingSid: string | null = null;

    private activeHostId: string | null = null;
    private activeHost: Host | null = null;
    private activeSid: string | null = null;

    /** Current terminal settings, loaded from the backend at init. */
    private settings: TerminalSettings = { fontSize: 14, scrollbackLines: 1000 };

    private tabStrip: HTMLElement;
    private terminalArea: HTMLElement;
    private emptyState: HTMLElement;
    private addBtn: HTMLButtonElement;

    constructor(tabStrip: HTMLElement, terminalArea: HTMLElement, addBtn: HTMLButtonElement) {
        this.tabStrip = tabStrip;
        this.terminalArea = terminalArea;
        this.addBtn = addBtn;

        this.tabStrip.setAttribute('role', 'tablist');
        this.tabStrip.setAttribute('aria-label', 'Terminal tabs');

        // Left/Right arrow key navigation (spec §5.9).
        this.tabStrip.addEventListener('keydown', (e: KeyboardEvent) => {
            if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return;
            e.preventDefault();
            const allTabs = this.visibleTabIds();
            if (allTabs.length === 0) return;
            const currentIdx = this.activeSid ? allTabs.indexOf(this.activeSid) : -1;
            let nextIdx: number;
            if (e.key === 'ArrowRight') {
                nextIdx = (currentIdx + 1) % allTabs.length;
            } else {
                nextIdx = currentIdx <= 0 ? allTabs.length - 1 : currentIdx - 1;
            }
            const targetSid = allTabs[nextIdx];
            const targetEl = this.tabEls.get(targetSid);
            if (targetEl) targetEl.focus();
            this.switchTab(targetSid);
        });

        // Drag-to-reorder: live-preview the drop position during dragover.
        this.tabStrip.addEventListener('dragover', (e: DragEvent) => {
            e.preventDefault();
            const dragging = this.draggingSid;
            if (!dragging) return;
            const dragEl = this.tabEls.get(dragging);
            if (!dragEl) return;
            const afterEl = this.getDragAfterElement(e.clientX, e.clientY, dragEl);
            if (afterEl) {
                this.tabStrip.insertBefore(dragEl, afterEl);
            } else {
                this.tabStrip.insertBefore(dragEl, this.addBtn);
            }
        });
        this.tabStrip.addEventListener('drop', (e: DragEvent) => {
            e.preventDefault();
        });

        this.emptyState = document.createElement('div');
        this.emptyState.className = 'empty-state';
        this.emptyState.textContent = 'Select a host to open a terminal';
        this.terminalArea.appendChild(this.emptyState);

        // [+] button: open a new tab for the active host.
        this.addBtn.addEventListener('click', () => {
            if (this.activeHost) {
                void this.openTab(this.activeHost);
            }
        });

        // Clipboard failures are surfaced two ways, both non-blocking and
        // never touching the SSH I/O path (term.onData → base64 App.Write):
        //  1. an inline error line in the affected terminal (spec §6.5), and
        //  2. an app-wide status notification (visible even when the terminal
        //     is not in view).
        clipboardController.setTerminalErrorHandler((err, errSid) => {
            showClipboardStatus(err);
            const wired = errSid ? this.terminals.get(errSid) : undefined;
            if (!wired) return;
            try {
                wired.term.write(`\r\n\x1b[31m${err.message}\x1b[0m\r\n`);
            } catch {
                /* terminal may be disposed */
            }
        });
    }

    /**
     * Set the active host. Shows/hides tabs and terminals for that host.
     * Restores the last active tab if one exists for this host.
     */
    setActiveHost(host: Host | null): void {
        // Remember the current active tab for the old host.
        if (this.activeHostId && this.activeSid) {
            this.lastActivePerHost.set(this.activeHostId, this.activeSid);
        }

        this.activeHostId = host?.id ?? null;
        this.activeHost = host;

        // Update [+] button state.
        this.addBtn.disabled = !host;

        // Show/hide tab elements and terminal containers.
        for (const id of this.tabs.keys()) {
            const entry = this.tabs.get(id);
            const visible = host && entry ? entry.hostID === host.id : false;
            const container = this.containers.get(id);
            if (container) container.classList.toggle('hidden', !visible || this.activeSid === null || this.activeSid !== id);
        }
        for (const id of this.errorTabs) {
            const visible = host ? this.getTabHostID(id) === host.id : false;
            const container = this.containers.get(id);
            if (container) container.classList.toggle('hidden', !visible || this.activeSid === null || this.activeSid !== id);
        }
        for (const [id, el] of this.tabEls) {
            const hostID = this.getTabHostID(id);
            el.classList.toggle('hidden', host ? hostID !== host.id : true);
        }

        // Retire every terminal: pending automatic copies are dropped and
        // late completions are ignored by the controller. A host switch
        // clears the active terminal for automatic copies (the restored
        // active tab re-sets it via switchTab).
        for (const sid of this.terminals.keys()) {
            clipboardController.retire(sid);
        }
        clipboardController.setActiveSid(null);

        // Restore the last active tab for this host, or pick the first visible one.
        if (host) {
            const lastActive = this.lastActivePerHost.get(host.id);
            if (lastActive && this.isTabValid(lastActive)) {
                this.switchTab(lastActive);
            } else {
                // No valid last active — pick the first tab for this host.
                const firstTab = this.visibleTabIds();
                if (firstTab.length > 0) {
                    this.switchTab(firstTab[0]);
                } else {
                    // No tabs at all for this host.
                    this.activeSid = null;
                    for (const [, container] of this.containers) {
                        container.classList.add('hidden');
                    }
                    this.emptyState.textContent = 'No terminal yet. Click [+] to open one.';
                    this.emptyState.style.display = 'flex';
                }
            }
        } else {
            // No host selected.
            this.activeSid = null;
            for (const [, container] of this.containers) {
                container.classList.add('hidden');
            }
            this.emptyState.textContent = 'Select a host to open a terminal';
            this.emptyState.style.display = 'flex';
        }

        this.dispatchTabsChanged();
    }

    /**
     * Open a new tab for the given host.
     */
    async openTab(host: Host): Promise<void> {
        const cols = 80;
        const rows = 24;
        let sid: string;
        try {
            sid = await OpenTab(host.id, cols, rows);
        } catch (err) {
            const msg = err instanceof Error ? err.message : String(err);
            // Show the error in a dedicated (non-terminal) tab so the user
            // can see what went wrong and close it when done.
            const container = document.createElement('div');
            container.className = 'terminal-container';
            container.classList.add('hidden');
            this.terminalArea.appendChild(container);
            this.createErrorTab(genErrorId(), container, host, msg);
            return;
        }

        // Create the terminal container.
        const container = document.createElement('div');
        container.className = 'terminal-container';
        container.classList.add('hidden');
        this.terminalArea.appendChild(container);

        // Create and wire the xterm.js instance, applying the user's
        // font size / scrollback settings at creation time.
        const wired = createAndWireTerminal(container, sid, this.settings);

        this.tabs.set(sid, {
            sid,
            hostID: host.id,
            hostName: host.name || host.host,
            ended: false,
        });
        this.terminals.set(sid, wired);
        this.containers.set(sid, container);

        // Subscribe to session-closed to update tab UI (beyond what wireIO does).
        this.closedUnsubs.set(sid, EventsOn(`ssh:closed:${sid}`, () => {
            this.markEnded(sid);
        }));

        // Create the tab DOM element (insert before the [+] button).
        const tabName = this.getTabName(host.id, host.name || host.host);
        const tabEl = createTabEl(sid, host, tabName, {
            onClose: (s) => this.closeTab(s),
            onSwitch: (s) => this.switchTab(s),
            onDragStart: (s) => { this.draggingSid = s; },
            onDragEnd: () => { this.draggingSid = null; this.syncOrderFromDom(); },
            onEditName: (s, tabEl2, labelEl) => this.editTabName(s, tabEl2, labelEl),
        });
        this.tabStrip.insertBefore(tabEl, this.addBtn);
        this.tabEls.set(sid, tabEl);

        // If the new tab's host is the active host, show it and switch to it.
        if (host.id === this.activeHostId) {
            this.switchTab(sid);
        }

        this.dispatchTabsChanged();
    }

    /**
     * Close a tab: dispose terminal, call App.CloseTab, remove DOM.
     * Works for both real sessions and error tabs.
     */
    closeTab(sid: string): void {
        const isError = this.errorTabs.has(sid);

        // Unsubscribe the session-closed listener (real tabs only).
        const unsub = this.closedUnsubs.get(sid);
        if (unsub) unsub();
        this.closedUnsubs.delete(sid);

        // Dispose xterm.js (real tabs only).
        const wired = this.terminals.get(sid);
        if (wired) wired.dispose();
        this.terminals.delete(sid);

        // Retire the closed terminal's pending clipboard operations so late
        // completions cannot update the UI; if it was active, the remaining
        // active tab below receives focus via switchTab.
        clipboardController.retire(sid);

        // Remove the container from DOM.
        const container = this.containers.get(sid);
        if (container && container.parentNode) {
            container.parentNode.removeChild(container);
        }
        this.containers.delete(sid);

        // Call Go to close the session (real tabs only — no session on the Go
        // side for error tabs).
        if (!isError) {
            CloseTab(sid).catch(() => { /* already closed */ });
            this.tabs.delete(sid);
        } else {
            this.errorTabs.delete(sid);
        }

        // Remove tab DOM element.
        const tabEl = this.tabEls.get(sid);
        if (tabEl && tabEl.parentNode) {
            tabEl.parentNode.removeChild(tabEl);
        }
        this.tabEls.delete(sid);

        // If this was the active tab, switch to the next available one for this host.
        if (this.activeSid === sid) {
            this.activeSid = null;
            const remaining = this.visibleTabIds();
            if (remaining.length > 0) {
                this.switchTab(remaining[remaining.length - 1]);
            } else {
                this.emptyState.textContent = 'No terminal yet. Click [+] to open one.';
                this.emptyState.style.display = 'flex';
            }
        }

        this.dispatchTabsChanged();
    }

    /** List all open tab IDs (real sessions + error tabs) for the active host. */
    private visibleTabIds(): string[] {
        if (!this.activeHostId) return [];
        const ids: string[] = [];
        for (const [id, entry] of this.tabs) {
            if (entry.hostID === this.activeHostId) ids.push(id);
        }
        for (const id of this.errorTabs) {
            if (this.getTabHostID(id) === this.activeHostId) ids.push(id);
        }
        return ids;
    }

    /** Check if a tab sid is still valid (exists in tabs or errorTabs). */
    private isTabValid(sid: string): boolean {
        return this.tabs.has(sid) || this.errorTabs.has(sid);
    }

    /** Get the hostID for a tab (handles both real and error tabs). */
    private getTabHostID(sid: string): string {
        const entry = this.tabs.get(sid);
        if (entry) return entry.hostID;
        // Error tabs: hostID is stored in the tab element's dataset.
        const el = this.tabEls.get(sid);
        if (el) {
            const hostID = el.dataset.hostId;
            if (hostID) return hostID;
        }
        return '';
    }

    /**
     * Switch the active tab: show its terminal, hide others, fit + focus.
     * Works for both real sessions and error tabs.
     */
    switchTab(sid: string): void {
        if (!this.isTabValid(sid)) return;
        // A switch invalidates the previously active terminal's pending
        // automatic copies; the new active terminal may initiate copies.
        if (this.activeSid && this.activeSid !== sid) {
            clipboardController.invalidate(this.activeSid);
        }
        clipboardController.setActiveSid(sid);
        this.activeSid = sid;

        // Remember the last active tab for this host.
        if (this.activeHostId) {
            this.lastActivePerHost.set(this.activeHostId, sid);
        }

        // Hide all containers for this host, show the target.
        for (const [id, container] of this.containers) {
            container.classList.toggle('hidden', id !== sid);
        }

        // Update tab element active class (only visible tabs).
        for (const [id, el] of this.tabEls) {
            const isVisible = this.activeHostId ? this.getTabHostID(id) === this.activeHostId : false;
            el.classList.toggle('active', isVisible && id === sid);
            el.setAttribute('aria-selected', isVisible && id === sid ? 'true' : 'false');
        }

        // Hide the empty state.
        this.emptyState.style.display = 'none';

        // Fit and focus the active terminal.
        const wired = this.terminals.get(sid);
        if (wired) {
            try {
                wired.fit.fit();
            } catch { /* may be detached */ }
            wired.term.focus();
        }
    }

    /** Mark a tab as ended (session closed by remote). */
    private markEnded(sid: string): void {
        const entry = this.tabs.get(sid);
        if (!entry || entry.ended) return;
        entry.ended = true;

        const tabEl = this.tabEls.get(sid);
        if (tabEl) {
            tabEl.classList.add('ended');
            const label = tabEl.querySelector('.tab-label');
            if (label) {
                label.textContent = `${label.textContent} (closed)`;
            }
        }
    }

    /**
     * Generate a sequential tab display name for a host (e.g., "testhost-1", "testhost-2").
     * The counter is per-host and monotonically increasing.
     */
    private getTabName(hostId: string, hostDisplayName: string): string {
        const count = (this.tabCounter.get(hostId) ?? 0) + 1;
        this.tabCounter.set(hostId, count);
        const base = shortName(hostDisplayName);
        return `${base}-${count}`;
    }

    /** Replace the tab label with an inline text input for renaming. */
    private editTabName(sid: string, tabEl: HTMLElement, label: HTMLElement): void {
        editTabName(sid, tabEl, label, () => {
            /* name committed in the inline input */
        });
    }

    /** Create a tab that shows a connection error (used when OpenTab fails). */
    private createErrorTab(
        id: string,
        container: HTMLDivElement,
        host: Host,
        errorMsg: string,
    ): void {
        const tabEl = createTabEl(id, host, undefined, {
            onClose: (s) => this.closeTab(s),
            onSwitch: (s) => this.switchTab(s),
            onDragStart: (s) => { this.draggingSid = s; },
            onDragEnd: () => { this.draggingSid = null; this.syncOrderFromDom(); },
            onEditName: () => { /* error tabs cannot be renamed */ },
        });
        tabEl.classList.add('ended');
        const label = tabEl.querySelector('.tab-label');
        if (label) label.textContent = errorTabLabel(host.name || host.host);

        this.tabStrip.insertBefore(tabEl, this.addBtn);
        this.tabEls.set(id, tabEl);
        this.errorTabs.add(id);
        this.containers.set(id, container);

        // Show the error inside the terminal container.
        renderConnectionError(container, errorMsg);

        // If this host is active, show it.
        if (host.id === this.activeHostId) {
            this.switchTab(id);
        }

        this.dispatchTabsChanged();
    }

    /** Dispatch TABS_CHANGED_EVENT with the current set of hosts that have tabs. */
    private dispatchTabsChanged(): void {
        const hostsWithTabs = new Set<string>();
        for (const [, entry] of this.tabs) {
            hostsWithTabs.add(entry.hostID);
        }
        for (const id of this.errorTabs) {
            const hostID = this.getTabHostID(id);
            if (hostID) hostsWithTabs.add(hostID);
        }
        const payload: TabsChangedPayload = { hostsWithTabs };
        document.dispatchEvent(new CustomEvent<TabsChangedPayload>(TABS_CHANGED_EVENT, { detail: payload }));
    }

    /**
     * Update the cached settings and apply them live to all open terminals.
     * Font size and scrollback are mutable xterm.js options, so they can be
     * changed on a running terminal without recreating it. After updating the
     * active terminal's options we re-fit it so the new font size is reflected
     * in the layout immediately.
     */
    applySettings(s: TerminalSettings): void {
        this.settings = { ...s };
        for (const sid of this.terminals.keys()) {
            const wired = this.terminals.get(sid);
            if (!wired) continue;
            try {
                wired.term.options.fontSize = s.fontSize;
                wired.term.options.scrollback = s.scrollbackLines;
            } catch {
                /* terminal may be disposed */
            }
            // Re-fit the active terminal so the new font size takes effect.
            if (sid === this.activeSid) {
                try {
                    wired.fit.fit();
                } catch {
                    /* container may be detached */
                }
            }
        }
    }

    /**
     * Find the tab element that should come after the pointer position.
     * Used to live-preview the drop position during dragover: returns the
     * first same-host tab whose horizontal midpoint is to the right of the
     * pointer, or null if the dragged tab should be placed at the end.
     */
    private getDragAfterElement(x: number, y: number, draggingEl: HTMLElement): HTMLElement | null {
        const siblings = Array.from(this.tabStrip.querySelectorAll<HTMLElement>('.tab'))
            .filter((t) => t !== draggingEl && !t.classList.contains('hidden'));
        for (const t of siblings) {
            const rect = t.getBoundingClientRect();
            const midX = rect.left + rect.width / 2;
            // Only consider tabs on the same vertical band and to the right of the pointer.
            if (y >= rect.top && y <= rect.bottom && x < midX) {
                return t;
            }
        }
        return null;
    }

    /**
     * Rebuild this.tabs / this.errorTabs so their insertion order matches the
     * current DOM order of the tab strip. Because Map and Set both preserve
     * insertion order, and visibleTabIds() iterates them in order, keeping the
     * DOM order in sync keeps keyboard navigation and per-host ordering
     * consistent with the user's manual arrangement.
     */
    private syncOrderFromDom(): void {
        const domOrder: string[] = Array.from(this.tabStrip.querySelectorAll<HTMLElement>('.tab'))
            .map((el) => el.dataset.sid)
            .filter((id): id is string => typeof id === 'string' && id.length > 0);

        for (const id of domOrder) {
            // Re-insert in DOM order to reorder without losing entries.
            const entry = this.tabs.get(id);
            if (entry) {
                this.tabs.delete(id);
                this.tabs.set(id, entry);
            }
            if (this.errorTabs.has(id)) {
                this.errorTabs.delete(id);
                this.errorTabs.add(id);
            }
        }
    }
}