# Chapter 06: Wails API Interface Contract

## 6.1 Overview

The Wails binding layer is the single communication channel between the Go backend and the TypeScript frontend. This chapter defines every method and event in the contract.

### Principles

1. **JS → Go** uses Wails-bound methods (synchronous calls with return values).
2. **Go → JS** uses Wails events (asynchronous, high-frequency output).
3. **All SSH byte payloads are base64-encoded** to ensure binary safety over the JSON-based Wails bridge. Clipboard text remains a Unicode string and is not base64-encoded.
4. **Method names are PascalCase** (Wails convention for exported Go methods).
5. **Event names are lower-kebab-case** with a domain prefix.

## 6.2 Bound Methods (JS → Go)

### 6.2.1 App Struct

```go
package main

type App struct {
    ctx       context.Context
    store     *store.EncryptedDB
    hosts     *store.HostRepo
    settings  *store.SettingsRepo
    mgr       *sshmgr.Manager
    clipboard *clipboard.Service
    dbPath    string
    salt      []byte
}
```

All methods below are on `*App` and are auto-bound by Wails.

---

### 6.2.2 Method Signatures

| Method | Signature (Go) | Signature (TS) | Description |
|--------|----------------|----------------|-------------|
| `GetHosts` | `func (a *App) GetHosts() ([]store.Host, error)` | `GetHosts(): Promise<Host[]>` | Return all host cards |
| `SaveHost` | `func (a *App) SaveHost(h store.Host) error` | `SaveHost(h: Host): Promise<void>` | Create or update a host card |
| `DeleteHost` | `func (a *App) DeleteHost(id string) error` | `DeleteHost(id: string): Promise<void>` | Delete a host card + close its sessions |
| `OpenTab` | `func (a *App) OpenTab(hostID string, cols, rows int) (string, error)` | `OpenTab(hostID: string, cols: number, rows: number): Promise<string>` | Open a new SSH session; returns sessionID |
| `Write` | `func (a *App) Write(sid string, data string) error` | `Write(sid: string, data: string): Promise<void>` | Write base64-encoded keystrokes to session stdin |
| `Resize` | `func (a *App) Resize(sid string, cols, rows int) error` | `Resize(sid: string, cols: number, rows: number): Promise<void>` | Resize the remote PTY |
| `CloseTab` | `func (a *App) CloseTab(sid string) error` | `CloseTab(sid: string): Promise<void>` | Close a session tab |
| `UnlockDB` | `func (a *App) UnlockDB(passphrase string) error` | `UnlockDB(passphrase: string): Promise<void>` | Unlock the encrypted DB |
| `SetupDB` | `func (a *App) SetupDB(passphrase string) error` | `SetupDB(passphrase: string): Promise<void>` | First-run: set passphrase + create DB |
| `GetSettings` | `func (a *App) GetSettings() (map[string]string, error)` | `GetSettings(): Promise<Record<string,string>>` | Get all app settings |
| `SetSetting` | `func (a *App) SetSetting(key, value string) error` | `SetSetting(key: string, value: string): Promise<void>` | Set a single app setting |
| `ReadClipboard` | `func (a *App) ReadClipboard() (string, error)` | `ReadClipboard(): Promise<string>` | Read clipboard text through `internal/clipboard` |
| `WriteClipboard` | `func (a *App) WriteClipboard(text string) error` | `WriteClipboard(text: string): Promise<void>` | Write clipboard text through `internal/clipboard` |
| `GetVersion` | `func (a *App) GetVersion() string` | `GetVersion(): Promise<string>` | Return the application version (set via LDFLAGS at build time) |

### 6.2.3 Method Details

#### `OpenTab`

```go
func (a *App) OpenTab(hostID string, cols, rows int) (string, error) {
    // 1. Look up host from store
    h, err := a.hosts.Get(a.ctx, hostID)
    if err != nil {
        return "", fmt.Errorf("get host: %w", err)
    }

    // 2. Define onOut callback that emits Wails event
    onOut := func(data []byte) {
        b64 := base64.StdEncoding.EncodeToString(data)
        runtime.EventsEmit(a.ctx, "ssh:out:"+sid, b64)
    }

    // 3. Open session via sshmgr
    sid, session, err := a.mgr.OpenTab(a.ctx, hostID, *h, uint16(cols), uint16(rows), onOut)
    if err != nil {
        return "", err
    }

    // 4. Return sessionID to frontend
    return sid, nil
}
```

**Return value**: A new ULID string (the session ID). The frontend uses this to:
- Create the xterm.js instance
- Subscribe to `ssh:out:<sid>` and `ssh:closed:<sid>` events
- Pass to `Write`, `Resize`, `CloseTab`

**Error cases**:
- Host not found → `"host not found"`
- SSH dial timeout → `"dial: i/o timeout"`
- Auth failed → `"ssh: unable to authenticate"`
- PTY rejected → session opened in degraded mode (no error, but logged)

#### `Write`

```go
func (a *App) Write(sid string, data string) error {
    // data is base64-encoded keystrokes
    raw, err := base64.StdEncoding.DecodeString(data)
    if err != nil {
        return fmt.Errorf("decode keystrokes: %w", err)
    }

    sess, ok := a.mgr.GetSession(sid)
    if !ok {
        return fmt.Errorf("session %q not found", sid)
    }

    return sess.Write(raw)
}
```

**Note**: This is called on **every keystroke**. It must be fast (< 1 ms overhead). No I/O, no locking beyond the session's internal mutex.

#### `Resize`

```go
func (a *App) Resize(sid string, cols, rows int) error {
    sess, ok := a.mgr.GetSession(sid)
    if !ok {
        return fmt.Errorf("session %q not found", sid)
    }
    return sess.Resize(uint16(cols), uint16(rows))
}
```

**Note**: Called on every window resize. The remote PTY receives a `WindowChange` SSH request.

#### `CloseTab`

```go
func (a *App) CloseTab(sid string) error {
    return a.mgr.CloseTab(a.ctx, sid)
}
```

**Idempotent**: Calling `CloseTab` on an already-closed session returns `nil`.

#### Clipboard methods delegate to native adapters

The documented Go signatures are:

```go
func (a *App) ReadClipboard() (string, error)
func (a *App) WriteClipboard(text string) error
```

The corresponding generated TypeScript functions are:

```typescript
export function ReadClipboard(): Promise<string>;
export function WriteClipboard(text: string): Promise<void>;
```

Both App methods are **thin Wails bindings** over the clipboard service stored
in `App.clipboard`. Neither method constructs platform commands, selects an
adapter, or implements fallback logic; those responsibilities remain inside
`internal/clipboard`. The frontend imports both generated functions directly and
uses no browser clipboard fallback.

The native contract is as follows:

- **Adapters:** macOS uses `pbpaste`/`pbcopy`; Windows uses the platform
  PowerShell clipboard tools; Linux detects the session and builds an ordered
  adapter chain:

  The **XDG Desktop Portal** (`org.freedesktop.portal.Clipboard`, pure Go over
  D-Bus, no external CLI tool) is the primary adapter when a session bus is
  present. It works on both X11 and Wayland. If the portal is unavailable,
  the chain falls through to session-specific adapters:
  - **Wayland + XWayland** (`WAYLAND_DISPLAY` set or `XDG_SESSION_TYPE=wayland`,
    with `DISPLAY` also set): `wl-paste`/`wl-copy` → pure-Go X11 reader/owner →
    `xsel`.
  - **Native X11** (`DISPLAY` set, not Wayland): pure-Go X11 reader/owner →
    `xsel`.
  - **Pure Wayland** (`WAYLAND_DISPLAY` set or `XDG_SESSION_TYPE=wayland`,
    no `DISPLAY`): `wl-paste`/`wl-copy` only.

  Each X11 chain entry named "pure-Go X11 reader/owner" is a single adapter
  that performs both reads and writes without any external CLI tool.

  Wayland session detection checks both `XDG_SESSION_TYPE` (the standard
  indicator) and `WAYLAND_DISPLAY` (set by the compositor on all Wayland
  sessions). The latter is more reliable in environments where `XDG_SESSION_TYPE`
  may be absent (systemd services, containers, some display managers).

  The **pure-Go X11 selection reader/owner** (`internal/clipboard`,
  `BurntSushi/xgb`, no cgo, no external CLI tools) handles both reads and
  writes through the X11 protocol directly. Reads try CLIPBOARD then PRIMARY;
  writes claim the CLIPBOARD selection owner (`SetSelectionOwner`) and answer
  `SelectionRequest` events by converting the text to UTF-8 and replying with a
  `SelectionNotify` event. Because XWayland is a full X server, this adapter
  works on Wayland desktops with XWayland, so copy and paste function even
  when `wl-clipboard` is not installed. No external tool (`xclip`, `xsel`) is
  required for the X11 path.
- **Text transport:** Unicode text crosses Wails as a Go string or TypeScript
  string and reaches native tools through stdin/stdout. Clipboard text is never
  placed in command-line arguments and is not base64-encoded.
- **Execution:** Every read or write has its own context and timeout. Adapters
  try suitable alternatives in a documented order only after a definite
  execution failure; merely finding a tool on `PATH` does not select the result.
  If a write outcome is ambiguous, the adapter reports an error rather than
  retrying another writer and potentially duplicating the write.
- **Linux selection and ownership:** Reads and writes use `CLIPBOARD`, never
  `PRIMARY`, for CLI tools; the pure-Go reader may additionally fall back to
  the PRIMARY selection when CLIPBOARD is empty or unowned. Wayland adapters
  are used when Wayland is available, followed by suitable X11 alternatives
  after definite failure. Timeout cleanup may stop only helper processes
  started by that operation; it must never kill a process that owns the
  clipboard selection. Unsafe ownership handling returns an error.
- **Results:** A successful read resolves to a string, including `""` for an
  empty clipboard. A rejection always represents an error and is never confused
  with empty content. Writes resolve only after the native operation completes.

The error codes and visibility rules are defined in section 6.5. Clipboard
failures never block SSH input/output or crash the application.

#### `UnlockDB`

```go
func (a *App) UnlockDB(passphrase string) error {
    key, err := store.DeriveKey([]byte(passphrase), a.salt)
    if err != nil {
        return fmt.Errorf("derive key: %w", err)
    }
    db, err := store.OpenWithKey(a.ctx, a.dbPath, key)
    if err != nil {
        return fmt.Errorf("open db: %w", err)
    }
    a.store = db
    a.hosts = store.NewHostRepo(db.DB(), key)
    return nil
}
```

**Error on wrong passphrase**: SQLCipher returns "file is not a database" — map to `"wrong passphrase"`.

## 6.3 Events (Go → JS)

### 6.3.1 Event Catalog

| Event Name | Payload | Frequency | Description |
|-----------|---------|-----------|-------------|
| `ssh:out:<sessionID>` | `string` (base64) | Very high (every 32 KB chunk or less) | Terminal output bytes |
| `ssh:closed:<sessionID>` | `null` (no payload) | Low (once per session end) | Remote closed the session |
| `hosts:updated` | `null` | Low (after CRUD ops) | Host list changed; frontend should refetch |

### 6.3.2 Event Naming Convention

```
<domain>:<action>[:<identifier>]
```

- `domain`: `ssh`, `hosts`, `app`
- `action`: `out`, `closed`, `updated`
- `identifier`: session ID (ULID) or host ID

### 6.3.3 Payload Format

| Event | Payload Type | Encoding |
|-------|-------------|----------|
| `ssh:out:<sid>` | `string` | base64 of raw terminal bytes |
| `ssh:closed:<sid>` | *(no payload)* | — |
| `hosts:updated` | *(no payload)* | — |

> **Why base64?** Terminal output contains arbitrary binary bytes (ESC sequences, NUL, high-bit bytes). Passing them as a JSON string would corrupt any byte ≥ 0x80 or = 0x0A (newline). Base64 guarantees round-trip fidelity.

## 6.4 TypeScript Type Definitions

The Wails-generated types in `frontend/wailsjs/go/main/App.d.ts` use **individual exported functions** (not a class):

```typescript
// Auto-generated by Wails — do not edit
export function GetHosts(): Promise<Array<main.Host>>;
export function SaveHost(arg1: any): Promise<void>;
export function DeleteHost(arg1: string): Promise<void>;
export function OpenTab(arg1: string, arg2: number, arg3: number): Promise<string>;
export function Write(arg1: string, arg2: string): Promise<void>;
export function Resize(arg1: string, arg2: number, arg3: number): Promise<void>;
export function CloseTab(arg1: string): Promise<void>;
export function UnlockDB(arg1: string): Promise<void>;
export function SetupDB(arg1: string): Promise<void>;
export function GetSettings(): Promise<Record<string, string>>;
export function SetSetting(arg1: string, arg2: string): Promise<void>;
export function ReadClipboard(): Promise<string>;
export function WriteClipboard(text: string): Promise<void>;
```

The `Host` type is defined in `frontend/wailsjs/go/models.ts`:

```typescript
export namespace main {
    export class Host {
        id: string;
        name: string;
        host: string;
        port: number;
        user: string;
        auth_type: string;    // "key" | "password"
        auth_secret: string;  // AES-GCM encrypted, base64
        shell: string;
        init_cmds: string[];
        color: string;
        created_at: string;
        updated_at: string;

        static createFrom(source: any = {}) {
            return new Host(source);
        }

        constructor(source: any = {}) {
            if ("string" === typeof source || source instanceof String) {
                let json = source;
                source = JSON.parse(json);
            }
            for (const property in source) {
                (this as any)[property] = source[property];
            }
        }
    }
}
```

> **Note**: These are individual exported functions, not a class. The `arg1`, `arg2` parameter naming is Wails' auto-generated convention; the frontend source code imports and calls them by name (e.g. `import { GetHosts, SaveHost } from "../wailsjs/go/main/App"`).

## 6.5 Error Contract

All bound methods that can fail return a `Promise` that rejects with a string error message (Wails convention). The frontend should:

1. **Display** the error in the relevant tab or modal.
2. **Not** show a generic alert for SSH errors — instead, write the error into the terminal output area (e.g., `\r\n\x1b[31mConnection error: <msg>\x1b[0m\r\n`).
3. **Distinguish** between "host not found" (UI error) and "dial timeout" (network error) for different UX.

### Error Message Format

```
<component>: <detail>
```

Examples:
- `store: host not found`
- `ssh: dial tcp 10.0.0.1:22: i/o timeout`
- `ssh: handshake failed: ssh: unable to authenticate, attempted methods [none publickey], no supported methods remain`
- `pty: request failed: ssh: channel request rejected`

### Clipboard failures use stable codes and visible errors

Clipboard failures use a stable code after the `clipboard:` component prefix:
`clipboard: <code>: <detail>`. The frontend displays the resulting error in the
relevant terminal, tab, or status notification, and every failure is reported
to the user.

| Code | Meaning |
|------|---------|
| `no_tool` (no tool) | No suitable native clipboard tool is available |
| `permission_denied` (permission denied) | The operating system or helper denies clipboard access |
| `timeout` | The operation exceeds its context deadline |
| `unavailable` | The clipboard session or selection is unavailable, or ownership cannot be handled safely |
| `closed` | The terminal, application, or adapter closes while the operation is pending |
| `unknown` | The native failure cannot be classified with a more specific code |

A successful read resolves to `""` when the clipboard is empty; this is not an
error and does not trigger a fallback. A rejection always represents an error.
Failed or stale reads never call `term.paste`. Clipboard failures are visible to
the user and never interrupt SSH I/O or crash the application.

**Automatic vs. explicit error visibility:** Automatic copies (triggered by
text selection) suppress `no_tool` errors to avoid noisy notifications in
headless or environments without a detected clipboard backend. Explicit copies
(via context menu or keyboard shortcut) still surface `no_tool` errors so the
user knows their deliberate request couldn't complete.

## 6.6 Concurrency & Thread Safety

| Concern | Handling |
|---------|----------|
| Multiple `Write` calls in rapid succession | Serialized by the `*ssh.Session` internal write lock |
| `Resize` called concurrently with `Write` | `WindowChange` is a separate SSH channel request; safe to call concurrently |
| `CloseTab` called while `Write` is in-flight | `CloseTab` closes the session; in-flight `Write` returns an error (session closed) — frontend ignores this as expected |
| `OpenTab` called while a previous tab to same host is still open | Independent sessions; the shared `*ssh.Client` is used concurrently by multiple sessions (safe per `golang.org/x/crypto/ssh`) |
| Copy requests from multiple tabs | One application-wide `ClipboardController` serializes requests in FIFO order; automatic copies are active-tab only and use latest-request-wins arbitration for pending requests |
| Explicit Copy versus automatic Copy | Explicit Copy cancels pending automatic copies and remains queued behind any already-running native write, so its value is written last |
| Tab closure, switching, or disposal | Invalidate pending frontend operations and suppress late completions; an already-running native operation cannot be cancelled |
| Paste reads | Use a per-terminal operation token and timeout; close, hide, or supersession makes a result stale, and stale or failed reads never call `term.paste` |
| Native clipboard adapters | Each operation has its own context and timeout; ordered fallback occurs only after definite execution failure, and ambiguous writes return an error |

## 6.7 Wails Configuration

```go
// main.go
func main() {
    wails.Run(&options.App{
        Title:     "xssh",
        Width:     1200,
        Height:    800,
        MinWidth:  800,
        MinHeight: 500,
        BackgroundColour: &options.RGBA{R: 30, G: 30, B: 30, A: 1},
        WindowStartHidden: true,
        OnStartup:  startup,
        OnShutdown: shutdown,
        OnDomReady: onDomReady,
        Bind: []interface{}{
            &app,
        },
    })
}
```

## 6.8 Event Subscription Lifecycle

The frontend must manage event subscriptions to avoid memory leaks. Wails v2's `EventsOn` returns an **unsubscribe closure** (`() => void`); call the returned function to remove just that specific listener:

```typescript
import { EventsOn } from "../wailsjs/runtime/runtime";
import { CloseTab } from "../wailsjs/go/main/App";

// When creating a tab:
const unsubOut    = EventsOn(`ssh:out:${sid}`, handler);
const unsubClosed = EventsOn(`ssh:closed:${sid}`, closedHandler);

// When closing a tab:
unsubOut();    // Remove output event listener
unsubClosed(); // Remove closed event listener
term.dispose();  // Destroy xterm.js instance
CloseTab(sid);   // Close the Go session
```

`EventsOff(...eventNames)` is also available for bulk removal of all listeners on one or more event names.

> **Note**: `EventsOn` returns a per-listener unsubscribe closure. Failing to call it during teardown causes the handler to accumulate and slow down output delivery.
>
> **Regeneration note**: `frontend/wailsjs/**` is auto-regenerated by `wails build`. The `EventsOn` unsubscribe-closure contract above must survive every regeneration; the stock Wails runtime of some v2 versions returns `window.runtime.EventsOnMultiple(...)` (possibly `undefined`). If a regenerated binding does not return a closure, add a thin adapter in a non-regenerated file (e.g. `src/runtime.ts`) that wraps `EventsOn` to return a closure, and update `hosts.ts`, `xterm.ts`, and `tabs.ts` to import from the adapter — one source of truth only. The variant-agnostic unit tests in `frontend/wailsjs/wailsjs.test.ts` (which install a `window.runtime` mock harness) enforce this contract and must stay green across regenerations.
