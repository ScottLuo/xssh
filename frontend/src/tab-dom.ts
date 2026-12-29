// tab-dom.ts — creation and interaction helpers for tab strip DOM elements.
//
// Extracted from TabManager to keep the manager and this module each under
// the 600-line limit. Pure DOM construction/interaction; no clipboard or
// terminal lifecycle concerns live here.
import type { Host } from './types';

/** Truncate a host name to `max` characters for tab labels. */
export function shortName(name: string, max = 12): string {
    if (name.length <= max) return name;
    return `${name.slice(0, max - 1)}…`;
}

/** Options for createTabEl wiring. */
export interface TabDomOptions {
    /** Close this tab (both real and error tabs). */
    onClose: (sid: string) => void;
    /** Switch to this tab. */
    onSwitch: (sid: string) => void;
    /** A tab drag started for the given sid. */
    onDragStart: (sid: string) => void;
    /** The drag ended; sync the order from the current DOM. */
    onDragEnd: () => void;
    /** Double-click the label to start inline editing. */
    onEditName: (sid: string, tabEl: HTMLElement, labelEl: HTMLElement) => void;
}

/** Create the tab DOM element with label + close button. */
export function createTabEl(sid: string, host: Host, tabName: string | undefined, options: TabDomOptions): HTMLElement {
    const displayName = tabName ?? shortName(host.name || host.host);
    const tab = document.createElement('div');
    tab.className = 'tab';
    tab.dataset.hostId = host.id;
    tab.dataset.sid = sid;
    tab.setAttribute('role', 'tab');
    tab.setAttribute('tabindex', '0');
    tab.setAttribute('aria-label', `${displayName} tab`);
    tab.draggable = true;

    // Drag-to-reorder: set data on dragstart, sync order on dragend.
    tab.addEventListener('dragstart', (e: DragEvent) => {
        options.onDragStart(sid);
        tab.classList.add('tab-dragging');
        // dataTransfer may be null in some environments; guard both usages.
        if (e.dataTransfer) {
            e.dataTransfer.effectAllowed = 'move';
            try {
                e.dataTransfer.setData('text/sid', sid);
            } catch {
                /* setData can throw in some browsers */
            }
        }
    });
    tab.addEventListener('dragend', () => {
        tab.classList.remove('tab-dragging');
        options.onDragEnd();
    });

    const label = document.createElement('span');
    label.className = 'tab-label';
    label.textContent = displayName;
    label.title = 'Double-click to rename';

    const closeBtn = document.createElement('button');
    closeBtn.className = 'tab-close';
    closeBtn.textContent = '×';
    closeBtn.title = 'Close tab';
    closeBtn.setAttribute('aria-label', `Close ${displayName}`);
    closeBtn.addEventListener('click', (e: Event) => {
        e.stopPropagation();
        options.onClose(sid);
    });

    tab.addEventListener('click', () => options.onSwitch(sid));
    tab.addEventListener('keydown', (e: KeyboardEvent) => {
        if (e.key === 'Enter') options.onSwitch(sid);
    });
    // Middle-click closes the tab.
    tab.addEventListener('auxclick', (e: MouseEvent) => {
        if (e.button === 1) {
            e.preventDefault();
            options.onClose(sid);
        }
    });

    // Double-click on label to rename the tab.
    label.addEventListener('dblclick', (e: Event) => {
        e.stopPropagation();
        options.onEditName(sid, tab, label);
    });

    tab.appendChild(label);
    tab.appendChild(closeBtn);
    return tab;
}

/** Replace the tab label with an inline text input for renaming. */
export function editTabName(sid: string, tabEl: HTMLElement, label: HTMLElement, onCommit: (newName: string) => void): void {
    // Prevent double-editing.
    if (label.querySelector('input')) return;

    const currentName = label.textContent || '';
    const input = document.createElement('input');
    input.className = 'tab-label-edit';
    input.value = currentName;
    input.setAttribute('aria-label', 'Edit tab name');

    label.textContent = '';
    label.appendChild(input);
    input.focus();
    input.select();

    const commit = (): void => {
        const newName = input.value.trim();
        if (newName && newName !== currentName) {
            onCommit(newName);
            label.textContent = newName;
            tabEl.setAttribute('aria-label', `${newName} tab`);
        } else {
            label.textContent = currentName;
        }
    };

    input.addEventListener('blur', commit, { once: true });
    input.addEventListener('keydown', (e: KeyboardEvent) => {
        if (e.key === 'Enter') {
            e.preventDefault();
            input.blur(); // triggers commit
        } else if (e.key === 'Escape') {
            e.preventDefault();
            label.textContent = currentName;
            input.remove();
        }
    });
}