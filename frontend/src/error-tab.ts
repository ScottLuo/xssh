// error-tab.ts — helpers for connection-error tabs.
//
// When App.OpenTab fails, TabManager shows the failure in a dedicated
// (non-terminal) tab so the user can see what went wrong and close it when
// done. These helpers keep that presentation logic out of tabs.ts.
/** Truncate a host name to `max` characters for tab labels. */
function shortName(name: string, max = 12): string {
    if (name.length <= max) return name;
    return `${name.slice(0, max - 1)}…`;
}

/**
 * Generate a unique client-side identifier for error tabs (which never get a
 * real session ID from Go).
 */
export function genErrorId(): string {
    try {
        return `err-${crypto.randomUUID()}`;
    } catch {
        return `err-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`;
    }
}

/**
 * Render a connection-error message inside a terminal container (a plain
 * div, not an xterm.js instance).
 */
export function renderConnectionError(container: HTMLDivElement, errorMsg: string): void {
    const errorEl = document.createElement('div');
    errorEl.className = 'xssh-conn-error';
    errorEl.textContent = `Connection error: ${errorMsg}`;
    container.appendChild(errorEl);
}

/**
 * Render the label for an error tab: "<host> (error)".
 */
export function errorTabLabel(hostName: string): string {
    return `${shortName(hostName)} (error)`;
}