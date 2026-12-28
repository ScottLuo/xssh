# Chapter 02: System Architecture

## 2.1 High-Level Architecture

The frontend Tab Panel owns the shared `ClipboardGateway` and application-wide
`ClipboardController`. The Go backend owns `internal/clipboard`, which provides
native read/write adapters for macOS, Windows, and Linux Wayland/X11. Wails App
bindings delegate clipboard operations to that package.

```
┌─────────────────────────────────────────────────────────────────────┐
│                        Wails Desktop App                             │
│                                                                     │
│  ┌──────────────────────────┐       ┌────────────────────────────┐ │
│  │  FRONTEND (TS/JS)        │       │  BACKEND (Go)              │ │
│  │                          │       │                            │ │
│  │  ┌────────────────────┐  │       │  ┌──────────────────────┐  │ │
│  │  │ Host Panel         │  │       │  │ Wails App            │  │ │
│  │  │  - host cards      │──┼───────┼─▶│  (binding methods)   │  │ │
│  │  │  - add/edit/delete │  │ JS→Go │  │  OpenTab/Write/     │  │ │
│  │  └────────────────────┘  │       │  │  Resize/CloseTab    │  │ │
│  │                          │       │  └──────────┬───────────┘  │ │
│  │  ┌────────────────────┐  │       │             │               │ │
│  │  │ Tab Panel          │  │       │  ┌──────────▼───────────┐  │ │
│  │  │  - xterm.js x N   │──┼───────┼─▶│ ConnectionManager    │  │ │
│  │  │  - one per tab    │  │       │  │  (sshmgr package)    │  │ │
│  │  └────────────────────┘  │       │  │  - client reuse     │  │ │
│  │                          │       │  │  - session per tab  │  │ │
│  │  Events.on(...) ◀───────┼───────┼──│  - PTY + pump       │  │ │
│  │  (ssh:out:<sid>)        │ Go→JS │  └──────────────────────┘  │ │
│  │                          │       │                            │ │
│  └──────────────────────────┘       │  ┌──────────────────────┐  │ │
│                                     │  │ Store                │  │ │
│                                     │  │  (store package)     │  │ │
│                                     │  │  - EncryptedDB      │  │ │
│                                     │  │  - HostRepo         │  │ │
│                                     │  │  - SettingsRepo     │  │ │
│                                     │  └──────────────────────┘  │ │
│                                     └────────────────────────────┘ │
└─────────────────────────────────────────────────────────────────────┘
```

```
Clipboard copy and paste use this path:

┌──────────────────────────── Frontend ────────────────────────────┐
│ Tab Panel: ClipboardGateway + application-wide ClipboardController│
└───────────────────────────┬──────────────────────────────────────┘
                            │ generated Wails bindings (JS → Go)
                            ▼
┌──────────────────────────── Go Wails App ────────────────────────┐
│ ReadClipboard / WriteClipboard → internal/clipboard              │
└───────────────────────────┬──────────────────────────────────────┘
                            ▼
┌──────────────────────────────────────────────────────────────────┐
│ internal/clipboard: macOS, Windows, Linux Wayland/X11 adapters   │
│ per-operation context/timeout; ordered fallback after failure    │
└──────────────────────────────────────────────────────────────────┘
```

## 2.2 Module Boundaries

| Module | Responsibility | Depends On |
|--------|---------------|------------|
| `internal/store` | Encrypted SQLite: open/close, key derivation, CRUD for hosts & settings | `ncruces/go-sqlite3`, `crypto/*` |
| `internal/sshmgr` | SSH connection management: client reuse, session lifecycle, PTY, I/O pump | `golang.org/x/crypto/ssh`, `store` |
| `internal/clipboard` | Native clipboard read/write adapters for macOS, Windows, and Linux Wayland/X11 | Go standard library and platform clipboard tools |
| `app.go` (root) | Wails App struct and thin bindings; wires `store`, `sshmgr`, and `clipboard` | `store`, `sshmgr`, `clipboard`, `wails` |
| `main.go` (root) | Wails bootstrap, window config, startup sequence | `app.go`, `wails` |
| `frontend/` | UI rendering, tab management, `ClipboardGateway`, application-wide `ClipboardController`, and I/O coalescing | Wails JS runtime (auto-generated bindings) |

`App.ReadClipboard` and `App.WriteClipboard` are thin Wails bindings over
`internal/clipboard`. Platform command construction, adapter selection, and
fallback logic remain inside `internal/clipboard`; they do not remain in
`app.go`.

The binding contract is `ReadClipboard() (string, error)` and
`WriteClipboard(text string) error` in Go, with `ReadClipboard(): Promise<string>`
and `WriteClipboard(text: string): Promise<void>` in TypeScript.

### Dependency Rule

```
frontend  →  app.go  →  sshmgr  →  store
               │          (Wails)   (SSH)    (DB)
               └→ internal/clipboard → platform clipboard adapters
```

No reverse dependencies. `store` knows nothing about SSH; `sshmgr` reads host
config from `store` but never writes to it (only the Wails layer does, via
`HostRepo`). The clipboard package knows nothing about SSH, storage, tabs, or
frontend state.

## 2.3 Concurrency Model

```
Goroutine Layout at Runtime:

main goroutine
 └── Wails event loop
      ├── App.OpenTab() → spawns pump goroutines
      │    ├── pump stdout goroutine (per session)
      │    └── pump stderr goroutine (per session)
      ├── App.Write()   → synchronous write to session stdin
      ├── App.Resize()  → synchronous WindowChange request
      ├── App.ReadClipboard()/App.WriteClipboard()
      │    └── internal/clipboard operation with its own context and timeout
      └── App.CloseTab() → closes session, pump goroutines exit
```

### Concurrency Invariants

1. `ConnectionManager.mu` guards `clients` and `sessions` maps.
2. Each `Session` is safe for concurrent use: `stdin` writes are serialized by `*ssh.Session` internals; pump goroutines read from `stdout`/`stderr` independently.
3. Wails event-loop serialization does not remove the need to protect shared resources: `sshmgr` guards SSH resources, and clipboard operations follow the application-wide rules below.
4. On tab close: close stdin pipe → pump goroutines detect EOF → exit → no leaks.
5. `ClipboardGateway` uses the generated Wails bindings, and one application-wide `ClipboardController` serializes copy requests from all tabs in FIFO order.
6. Automatic copies are accepted only from the active tab. A newer pending automatic request replaces the older one (latest-request-wins), and an explicit Copy cancels all pending automatic requests.
7. An already-running native write cannot be cancelled. An explicit Copy remains later in the FIFO queue, so its value becomes the final clipboard value after that write completes.
8. Tab closure, terminal switching, and disposal invalidate pending frontend operations and suppress late completions; they do not permit stale results to update the UI or start another operation.
9. Clipboard failures are visible to the user and never block SSH I/O or crash the application.

Each native clipboard operation has its own context and timeout. Unicode text
passes through Wails as a string and through native tools' stdin/stdout, never
as command-line arguments. Ordered platform fallbacks run only after a definite
execution failure. Linux adapters use `CLIPBOARD`, not `PRIMARY`; timeout
cleanup never kills a process that owns the clipboard selection.

## 2.4 Data Flow

### Opening a Tab

```
User clicks host card
  → frontend calls App.OpenTab(hostID, cols, rows)
    → Go: look up Host from store
    → Go: get-or-create *ssh.Client for that host
    → Go: open *ssh.Session, request PTY, start Shell()
    → Go: register Session in Manager, start pump goroutines
    → Go: write initial commands to stdin (if configured)
    → Go: return new sessionID to frontend
  → frontend creates xterm.js instance, subscribes to Events
```

### Terminal I/O (Steady State)

```
User types in xterm.js
  → term.onData(data) → btoa(data) → App.Write(sid, b64)
    → Go: base64 decode → Session.stdin.Write(bytes)

Remote sends output
  → pump goroutine reads stdout → base64 encode
    → runtime.EventsEmit(ctx, "ssh:out:"+sid, b64)
      → frontend Events.on("ssh:out:"+sid) → atob(payload)
        → requestAnimationFrame → term.write(decoded)
```

### Clipboard copy requests follow shared ordering rules

```
Active terminal selection or explicit menu Copy
  → application-wide ClipboardController
    → FIFO copy queue across all tabs
      → ClipboardGateway.WriteClipboard (generated Wails binding)
        → App.WriteClipboard → internal/clipboard → native adapter
```

Automatic copies are active-tab only and use latest-request-wins arbitration for
pending requests. An explicit Copy cancels pending automatic copies but remains
in the FIFO queue behind any native write that is already running. Closing,
switching away from, or disposing a terminal invalidates pending frontend work
and suppresses late completions without cancelling an already-running native
operation.

### Clipboard paste reads validate operation tokens

```
Terminal Paste request
  → create a per-terminal operation token
  → ClipboardGateway.ReadClipboard (generated Wails binding)
    → App.ReadClipboard → internal/clipboard → native adapter
      (per-operation timeout and ordered fallback after definite failure)
  → if the token is still current and the read succeeds:
      exactly one term.paste(text) call
      → existing term.onData → base64 App.Write path → SSH stdin
```

A successful empty clipboard is distinct from a read error. Stale results after
close, hide, or supersession are discarded. Failed reads never call `term.paste`
and produce a visible error; they never interrupt SSH I/O. The complete error
contract is defined in Chapter 06.

Copy, Paste, Clear, Escape, and outside-click menu cleanup restore focus only to
a terminal that is still current, visible, and usable. Disposal never refocuses
a disposed terminal; tab management instead focuses any remaining active tab.

### Closing a Tab

```
User clicks tab close button
  → App.CloseTab(sid)
    → Go: close Session.stdin
    → Go: Session.sess.Close()
    → Go: remove from Manager.sessions
    → pump goroutines detect EOF → exit
  → frontend destroys xterm.js instance, removes tab DOM
```

## 2.5 Startup Sequence

```
main.go
  → wails.Run(App: &App{...})
    → App.Startup(ctx)
      → resolve data directory (platform-specific)
      → check if DB file exists
        → NO: show "set passphrase" UI → create DB with key
        → YES: show "enter passphrase" UI → unlock DB
      → load hosts from store → emit initial host list to frontend
      → ready
```

## 2.6 Shutdown Sequence

```
App.Shutdown(ctx)
  → close all sessions (for each sessionID in Manager)
  → close all *ssh.Client connections
  → close SQLite DB
  → zero the in-memory key (optional, best-effort)
```
