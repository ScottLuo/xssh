# Chapter 05: Frontend Specification

## 5.1 Tech Stack

| Component | Technology |
|-----------|-----------|
| Language | TypeScript (strict mode) |
| Terminal emulator | `@xterm/xterm` v5+ |
| Build tool | Vite |
| UI framework | Vanilla TypeScript (no framework) — Wails provides the window; keep it lightweight |
| CSS | Plain CSS or Tailwind CSS (optional) |

## 5.2 UI Layout

```
┌─────────────────────────────────────────────────────────────┐
│  [xssh title bar]                                           │
├────────────────────┬────────────────────────────────────────┤
│                    │  [Tab 1]  [Tab 2]  [Tab 3]  [+]       │
│  ┌──────────────┐  │────────────────────────────────────────│
│  │ Host Card 1  │  │                                        │
│  │ 🟢 web-01   │  │   xterm.js instance (active tab)        │
│  │ user@10.0.0.1│  │                                        │
│  │              │  │   $ cd /work                            │
│  └──────────────┘  │   $ ls                                  │
│  ┌──────────────┐  │   app/  bin/  docs/                     │
│  │ Host Card 2  │  │                                        │
│  │ 🟣 prod-db  │  │                                        │
│  │ root@10.0.1.5│  │                                        │
│  │              │  │                                        │
│  └──────────────┘  │                                        │
│  ┌──────────────┐  │                                        │
│  │ Host Card 3  │  │                                        │
│  │ 🟡 staging  │  │                                        │
│  │ dev@192.168.1│ │                                        │
│  │              │  │                                        │
│  └──────────────┘  │                                        │
│                    │                                        │
│  [+ Add Host]      │                                        │
│                    │                                        │
│  (left panel:      │                                        │
│   250px, resizable)│                                        │
└────────────────────┴────────────────────────────────────────┘
```

### Layout Rules

| Rule | Detail |
|------|--------|
| Left panel width | Fixed 250 px, resizable via a draggable divider (min 200 px, max 400 px) |
| Tab strip height | 36 px, horizontal scroll if too many tabs |
| Terminal area | Fills remaining space; xterm.js `fit` to container |
| Responsive | On window resize, xterm.js `ResizeObserver` triggers `Resize` to Go |

## 5.3 Host Panel

### 5.3.1 Host Card Rendering

Each host card displays:
- **Color indicator** (6 px left border or dot)
- **Name** (bold, truncated with ellipsis if > 20 chars)
- **Connection info** (user@host:port, smaller font, gray)
- **Edit/Delete** buttons on hover (or a context menu)

### 5.3.2 Host CRUD Operations

| Action | Behavior |
|--------|----------|
| **Add** | Opens a modal form: name, host, port, user, auth type, auth credential, shell, init commands (textarea, one command per line), color picker. Calls `SaveHost(host)` → Go persists to DB → refresh list. |
| **Edit** | Clicking a card's edit icon opens the same modal pre-filled. |
| **Delete** | Confirmation dialog → `DeleteHost(hostID)` → Go removes from DB + closes all open sessions to that host → refresh list. |
| **Open tab** | Clicking a card (not the edit/delete buttons) calls `OpenTab(hostID, cols, rows)` → creates a new tab. |

### 5.3.3 Host List Data

The host list is fetched from Go on startup via `GetHosts()`. After any CRUD operation, the frontend either refetches or updates the local array.

## 5.4 Tab Panel

### 5.4.1 Tab Manager

```typescript
interface Tab {
    id: string;          // session ID (ULID)
    hostID: string;
    hostName: string;
    term: Terminal;      // xterm.js instance
    el: HTMLDivElement;  // terminal container div
}

class TabManager {
    private tabs: Map<string, Tab>;
    private activeTabId: string | null;

    createTab(sessionId: string, hostId: string, hostName: string): Tab;
    closeTab(sessionId: string): void;
    switchTab(sessionId: string): void;
    getActiveTab(): Tab | null;
}
```

### 5.4.2 Tab Behavior

| Behavior | Detail |
|----------|--------|
| Click tab | Switch active xterm.js instance (show/hide DOM, or `term.focus()`) |
| Middle-click tab | Close the tab (calls `CloseTab(sid)`) |
| `[+]` button | Opens the active host card's new tab |
| Tab title | Displays `hostName` (or first 12 chars); if session ended, shows `(closed)` |
| Multiple tabs to same host | Each gets a new `sessionID` from Go; independent PTY |

### 5.4.3 Session Ended UX

When `ssh:closed:<sid>` event fires:
1. Write `\r\n\x1b[90m[session ended]\x1b[0m\r\n` to the terminal.
2. Mark the tab title with `(closed)`.
3. Optionally show a "Reconnect" button overlay (calls `OpenTab` again with same host).

## 5.5 xterm.js Integration

### 5.5.1 Terminal Creation

```typescript
import { Terminal } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";

function createTerminal(container: HTMLDivElement): { term: Terminal, fit: FitAddon } {
    const term = new Terminal({
        cursorBlink: true,
        fontSize: 14,
        fontFamily: "'JetBrains Mono', 'Fira Code', monospace",
        theme: {
            background: "#1e1e1e",
            foreground: "#d4d4d4",
            cursor: "#aeafad",
        },
        allowProposedApi: true,
    });

    const fit = new FitAddon();
    term.loadAddon(fit);
    term.open(container);
    fit.fit();

    return { term, fit };
}
```

### 5.5.2 Keystroke → Go

```typescript
term.onData((data: string) => {
    // data is a string of characters (UTF-8 encoded by xterm.js)
    // Encode as base64 for binary safety over Wails events
    const b64 = btoa(unescape(encodeURIComponent(data)));
    Write(sessionId, b64);
});
```

> **Note**: `btoa` works on Latin-1. For full Unicode safety with CJK characters, use `btoa(unescape(encodeURIComponent(data)))`.

### 5.5.3 Go → Terminal Output (Coalesced)

```typescript
let pending: string[] = [];
let flushing = false;

function subscribeOutput(sessionId: string, term: Terminal) {
    EventsOn(`ssh:out:${sessionId}`, (payload: string) => {
        // payload is base64-encoded bytes
        const binary = atob(payload);
        pending.push(binary);

        if (!flushing) {
            flushing = true;
            requestAnimationFrame(() => {
                term.write(pending.join(""));
                pending = [];
                flushing = false;
            });
        }
    });

    EventsOn(`ssh:closed:${sessionId}`, () => {
        term.write("\r\n\x1b[90m[session ended]\x1b[0m\r\n");
    });
}
```

### 5.5.4 Resize

```typescript
const resizeObserver = new ResizeObserver(() => {
    fit.fit();
    Resize(sessionId, term.cols, term.rows);
});
resizeObserver.observe(container);
```

### 5.5.5 Cleanup

When a tab is closed:
1. `resizeObserver.disconnect()`
2. `term.dispose()`
3. Remove the container div from the DOM
4. Call `CloseTab(sessionId)`

### 5.5.6 Right-Click Context Menu (Copy / Paste / Clear)

xterm.js is a headless renderer: it does not draw its own OS context menu. It
only renders to a DOM element and focuses a hidden internal `<textarea>` so that
keyboard events (typing and the native browser `paste` event for `Ctrl/Cmd+V`)
reach it. Because `rightClickSelectsWord` is enabled, a right-click is otherwise
hijacked to select the word under the cursor and the native menu is suppressed —
so there was no discoverable way to paste.

To fix this, `wireIO` attaches a `contextmenu` listener on the terminal element
(`term.element`, falling back to the container). On a right-click it:

1. **Suppresses** the native menu (`e.preventDefault()`).
2. **Re-focuses** the terminal (`term.focus()`) so that subsequent keyboard
   paste (`Ctrl/Cmd+V`) is reliable even after the user has interacted with the
   host panel or tab strip.
3. **Shows** a small custom menu (`.xssh-ctx-menu`) at the cursor with three
   items:
   - **Copy** — `copyToClipboard(term.getSelection())` (consistent with the
     auto-copy-on-selection path; the right-click-selected word is copied).
   - **Paste** — `readClipboard().then(t => t && term.paste(t))`. This routes
     the text through xterm's native `paste()` pipeline, which emits the
     `onData` event → the base64 encoder → `App.Write`, so **no other I/O code
     changes**. An empty or unreadable clipboard is a no-op.
   - **Clear** — `term.clear()`.

#### Clipboard Read Fallback Strategy

The Web Clipboard API (`navigator.clipboard.readText`) is unreliable in
Wails webviews (WebkitGTK, WebView2) due to transient user-activation
requirements and permission handling. `readClipboard()` therefore uses a
**two-layer fallback**:

| Layer | Method | When used |
|-------|--------|-----------|
| 1 | `navigator.clipboard.readText()` | Fastest; works on modern WebView2. |
| 2 | Go backend `ReadClipboard()` (native tools: `pbpaste` / `xclip` / `xsel` / `wl-paste` / `PowerShell Get-Clipboard`) | Falls back when Layer 1 rejects or returns empty. |

If **both** layers fail (e.g. no clipboard tool installed), paste is a silent
no-op — matching the pre-fix behavior for truly empty or inaccessible
clipboards.

The menu is dismissed on any outside pointer interaction (capture-phase
`pointerdown` on `document`), on the `Escape` key, or when `dispose()` is
called.

> **Keyboard equivalence**: `Ctrl/Cmd+V` (the native `paste` event on the
> internal textarea) performs the same paste when the terminal is focused; the
> right-click menu is the discoverable, focus-independent affordance.

> **Design choice**: `rightClickSelectsWord` is kept `true` to minimize behavior
> change — a right-click both selects the word *and* opens the menu, and the
> menu's **Copy** uses `getSelection()` so the word is copied. The menu's
> positioning is clamped to the viewport; styles live in `styles.css`
> (`.xssh-ctx-menu` / `.xssh-ctx-item`).

## 5.6 Frontend File Structure

```
frontend/
├── index.html
├── vite.config.ts
├── tsconfig.json
├── package.json
├── vitest.config.ts
└── src/
    ├── main.ts          // Entry point: passphrase → hosts → tabs
    ├── hosts.ts         // Host card rendering, CRUD modals, hosts:updated listener
    ├── tabs.ts          // TabManager: open/close/switch, keyboard nav
    ├── xterm.ts         // createTerminal, wireIO (rAF coalescing, resize, cleanup)
    ├── passphrase.ts    // First-run SetupDB / subsequent-run UnlockDB UI
    ├── types.ts         // Shared TypeScript types (Host, TabEntry, OPEN_TAB_EVENT)
    ├── styles.css       // Dark theme, layout, host cards, tab strip, modal
    └── test/
        └── setup.ts     // Test mocks (Terminal, FitAddon, ResizeObserver, rAF)
```

## 5.7 Wails Generated Bindings

Wails v2 auto-generates **individual exported functions** in `frontend/wailsjs/go/main/App.js` and `frontend/wailsjs/go/main/App.d.ts`, and in `frontend/wailsjs/runtime/runtime.js` and `frontend/wailsjs/runtime/runtime.d.ts`. These files are **auto-regenerated on every `wails build`** and must not be hand-edited.

> **Unit-testing note**: two binding variants exist in this repo's history — hand-written stubs (canonical on `main`, with an in-memory event registry and `window.runtime &&` guards) and stock Wails-regenerated bindings (the vendored Lea Anthony runtime, which delegates everything to `window.runtime`, absent under jsdom). The unit tests in `frontend/wailsjs/wailsjs.test.ts` are **variant-agnostic**: they install a `window.runtime` mock harness (simulating the Wails webview) before importing each module, and assert contract-level behavior (per-listener unsubscribe closure, bulk `EventsOff`, `EventsEmit` dispatch, Log/Window delegation) that must survive regeneration. Any future regeneration of `frontend/wailsjs` must keep this contract — in particular `EventsOn` must return a per-listener unsubscribe closure (see ch.06 §6.8), or a thin adapter must be added in a non-regenerated file (e.g. `src/runtime.ts`) to restore it.

The binding pattern is individual named-function exports — **not** a class or a const object:

```typescript
// Import Go-bound methods as individual functions
import {
    GetHosts,
    SaveHost,
    DeleteHost,
    OpenTab,
    Write,
    Resize,
    CloseTab,
    UnlockDB,
    SetupDB,
    GetSettings,
    SetSetting,
} from "../wailsjs/go/main/App";

// Import runtime event functions as individual functions
import { EventsOn, EventsOff, EventsOnce, EventsEmit, EventsOffAll } from "../wailsjs/runtime/runtime";
```

**Event subscription / unsubscribe:**

`EventsOn` returns an **unsubscribe closure** (`() => void`). Call the returned function to remove just that specific listener:

```typescript
// Subscribe — returns an unsubscribe closure
const unsubOut    = EventsOn(`ssh:out:${sessionId}`, (payload: string) => { ... });
const unsubClosed = EventsOn(`ssh:closed:${sessionId}`, () => { ... });

// Unsubscribe — call the closure
unsubOut();
unsubClosed();
```

`EventsOff(...eventNames)` removes **all** listeners for the given event name(s). Use it when you want to remove every handler for a specific event:

```typescript
// Remove ALL listeners for the given event names
EventsOff(`ssh:out:${sessionId}`, `ssh:closed:${sessionId}`);
```

> **Note**: `EventsOn` returns a per-listener unsubscribe closure (preferred for granular cleanup). `EventsOff` is a bulk removal for one or more event names. Store the closure returned by `EventsOn` and call it during component/tab/terminal teardown.

## 5.8 Performance Requirements

| Metric | Target |
|--------|--------|
| Tab open (DOM + xterm.js init) | < 100 ms |
| Output render (coalesced via rAF) | 60 FPS for 1 MB/s throughput |
| Host list render (50 cards) | < 50 ms |
| Memory per tab | < 20 MB (xterm.js buffer) |

## 5.9 Accessibility

- Tab strip uses `role="tablist"` with keyboard navigation (Left/Right arrows, Enter to activate).
- Host cards are focusable and activatable via Enter/Space.
- Color indicators are supplemented with text (colorblind-friendly).
