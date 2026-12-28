// tabs.ts — entry point for the terminal tab panel.
//
// Wires the tab strip + terminal area + [+] button together and delegates
// all lifecycle management to TabManager (tab-manager.ts).
//
// - Creates the tab strip (horizontal, scrollable) + terminal area.
// - Adds a [+] button to open new tabs for the active host.
// - Listens for SELECT_HOST_EVENT to switch the active host view.
import { TabManager } from './tab-manager';
import { loadTerminalSettings, type TerminalSettings } from './settings';
import type { Host } from './types';
import {
    SELECT_HOST_EVENT,
    SETTINGS_CHANGED_EVENT,
} from './types';

/**
 * Initialize the tab panel.
 *
 * @returns a cleanup function that removes all event listeners.
 */
export function initTabs(container: HTMLElement): () => void {
    container.innerHTML = '';
    container.className = 'right-panel';

    const tabStrip = document.createElement('div');
    tabStrip.className = 'tab-strip';
    container.appendChild(tabStrip);

    const addBtn = document.createElement('button');
    addBtn.className = 'tab-add';
    addBtn.textContent = '+';
    addBtn.title = 'Open new terminal for this host';
    addBtn.setAttribute('aria-label', 'Open new terminal');
    addBtn.disabled = true;
    tabStrip.appendChild(addBtn);

    const terminalArea = document.createElement('div');
    terminalArea.className = 'terminal-area';
    container.appendChild(terminalArea);

    const mgr = new TabManager(tabStrip, terminalArea, addBtn);

    // Listen for SELECT_HOST_EVENT to switch the active host.
    const onSelectHost = (e: Event): void => {
        const host = (e as CustomEvent<Host>).detail;
        if (host && typeof host.id === 'string') {
            mgr.setActiveHost(host);
        }
    };
    document.addEventListener(SELECT_HOST_EVENT, onSelectHost);

    // Load the persisted terminal settings so newly opened tabs inherit the
    // user's font size / scrollback.
    void loadTerminalSettings().then((s) => {
        mgr.applySettings(s);
    });

    // Apply settings live to all open terminals when the user saves them.
    const onSettingsChanged = (e: Event): void => {
        const s = (e as CustomEvent<TerminalSettings>).detail;
        if (s && typeof s.fontSize === 'number') {
            mgr.applySettings(s);
        }
    };
    document.addEventListener(SETTINGS_CHANGED_EVENT, onSettingsChanged);

    return () => {
        document.removeEventListener(SELECT_HOST_EVENT, onSelectHost);
        document.removeEventListener(SETTINGS_CHANGED_EVENT, onSettingsChanged);
    };
}