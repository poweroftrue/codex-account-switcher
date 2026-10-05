# CXA - Codex Account Switcher

**A fast, beautiful CLI to manage multiple OpenAI Codex accounts.**

[![Go](https://img.shields.io/badge/Go-1.21+-00ADD8?style=flat-square&logo=go)](https://go.dev)
[![License](https://img.shields.io/badge/License-MIT-green?style=flat-square)](LICENSE)

---

## Features

- **Instant switching** — Directory-based storage (no zip/unzip delays)
- **Beautiful TUI** — Interactive interface powered by [Charm](https://charm.sh)
- **Session sharing** — Share threads and history between accounts
- **Live credentials** — Token refreshes persist directly to the selected account
- **Secure** — Authentication stays isolated per account

---

## Installation

### Homebrew (macOS/Linux)

```bash
brew install delhombre/tap/cxa
```

### Go Install

```bash
go install github.com/delhombre/cxa/cmd/cxa@latest
```

### From Source

```bash
git clone https://github.com/delhombre/cxa.git
cd cxa
make install
```

---

## Quick Start

```bash
# Save your current account
cxa save personal

# Enable one fork-compatible shared Codex home
cxa share enable

# Add another account without revoking the current account
cxa login work

# Switch between accounts
cxa switch work
cxa switch personal

# Exercise renewal even while the access token is still valid
cxa refresh work

# Or use the interactive TUI
cxa
```

---

## Commands

| Command             | Description                     |
| ------------------- | ------------------------------- |
| `cxa`               | Launch interactive TUI          |
| `cxa list`          | List all saved accounts         |
| `cxa switch <name>` | Switch to an account            |
| `cxa save <name>`   | Save current session as account |
| `cxa login <name>`  | Safely sign in to another account |
| `cxa refresh [name]` | Force renewal without switching accounts |
| `cxa current`       | Show active account             |
| `cxa share enable`  | Enable session sharing          |
| `cxa share status`  | Show sharing configuration      |
| `cxa version`       | Print version                   |

### Aliases

- `cxa ls` → `cxa list`
- `cxa sw <name>` → `cxa switch <name>`
- `cxa use <name>` → `cxa switch <name>`

---

## TUI Preview

```
╭──────────────────────────────────────────╮
│  Codex Accounts                          │
├──────────────────────────────────────────┤
│  ● bruno          (current)              │
│  ○ work                                  │
│  ○ client-project                        │
├──────────────────────────────────────────┤
│  enter: check/switch  |  l: sign in        │
│  /: filter           |  q: quit           │
╰──────────────────────────────────────────╯
```

---

## Session Sharing

Share sessions, threads, and history between accounts while keeping authentication separate. CXA keeps one physical `~/.codex` home so Codex can safely resume and fork every shared thread. `~/.codex/auth.json` selects a live per-account credential file, so token rotations are written directly to the correct account.

```bash
cxa share enable   # Enable global sharing
cxa share status   # View current configuration
cxa share disable  # Disable sharing
```

CXA automatically migrates the external session symlinks created by versions 0.1.0 and 0.1.1 the next time sharing is enabled or an account is switched.

Use `cxa login <name>` instead of `codex login` when adding or reauthenticating an account. CXA runs browser login in an empty private `CODEX_HOME`; the selected account stays available throughout the login. It validates the saved account's workspace and user identity before adopting new credentials. Cancelling login does not undo an account switch made while the browser was open.

CXA renews ChatGPT access tokens that expire within one minute before switching accounts. Concurrent CXA renewals are serialized, rotated credentials are saved atomically, and unrelated credential fields are preserved. A failed renewal leaves the selected account unchanged. Invalidated, reused, expired, or revoked refresh tokens require a new sign-in, not repeated refresh attempts: the TUI and interactive `cxa switch` open the isolated login flow; noninteractive commands return an error.

`cxa refresh [name]` forces a real refresh-token grant, including when the access token is still valid. Omitting the name checks the selected account. This does not switch accounts or create a Codex conversation. In the TUI, Enter also rechecks the current account; `l` signs in to the highlighted account.

After a successful shared-home switch (including reselecting the current account), login, or refresh of the selected account, CXA automatically restarts an already-running Codex background server with `codex app-server daemon restart`. Codex 0.160.0 otherwise keeps the old account in that server even when a new terminal client starts. CXA does not start a stopped server, restart after a failed credential operation, or restart when refreshing an inactive account.

The restart can interrupt active Codex work and disconnect attached clients. Finish active work before switching, signing in, or refreshing the selected account. Standalone `codex --no-daemon` processes still need to be reopened. Full-home switching is refused while a background server is running; enable shared-home mode with `cxa share enable` first so its socket and PID record are not deleted.

If the restart fails, the new credentials and account selection remain saved. CXA reports the synchronization error rather than claiming success; retry with `cxa switch <name>` or run `codex app-server daemon restart`. CXA cannot prevent another application from revoking credentials or make a server-revoked refresh token valid. Do not restore old credential backups after rotation.

---

## Data Locations

| Path                           | Purpose                           |
| ------------------------------ | --------------------------------- |
| `~/.codex`                     | Active shared sessions and state  |
| `~/codex-data/accounts/<name>` | Live credentials and settings     |
| `~/codex-data/shared/`         | Legacy 0.1.x migration source     |
| `~/.codex-switch/state.json`   | Current/previous account tracking |

---

## Development

```bash
# Run in dev mode
make dev

# Run tests
make test

# Build binary
make build

# Install locally
make install
```

---

## Credits

Inspired by [bashar94/codex-cli-account-switcher](https://github.com/bashar94/codex-cli-account-switcher).

Built with [Charm](https://charm.sh) libraries:

- [Bubble Tea](https://github.com/charmbracelet/bubbletea) — TUI framework
- [Lip Gloss](https://github.com/charmbracelet/lipgloss) — Styling
- [Bubbles](https://github.com/charmbracelet/bubbles) — Components

---

## License

MIT License — see [LICENSE](LICENSE)
