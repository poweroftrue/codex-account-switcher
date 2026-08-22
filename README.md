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
│  enter: switch  •  /: filter  •  q: quit │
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

Use `cxa login <name>` instead of `codex login` when adding or reauthenticating an account. CXA detaches the current credential before launching Codex, preventing Codex from revoking the saved account. Start a new Codex process after switching because already-running processes keep their cached account.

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
