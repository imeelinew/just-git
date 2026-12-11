# ship

Agent-native Git commit and push HUD with a live clickable TUI. Written in Go with zero CGO and zero daemon.

Agents inspect repository status and recent commit history in one command, choose the commit message format and language themselves, and commit, amend, or push directly with zero external API latency. Humans keep a live interactive TUI with one-click **Commit**, **Push**, and a clickable commit-language switcher — synced in real time with agent activity via `~/.ship/state.json`.

## Install

```sh
./install.sh
```

Installs `ship` to `~/.local/bin/ship` and installs the global agent skill to `~/.agents/skills/ship/SKILL.md`.

## Quick Start

```sh
# Open the live clickable TUI in any Git repository
ship

# Open idempotently in a Rex side pane (auto-stacks below `pace` if open)
ship open

# Agent workflow: inspect status + recent commit style in one call, then ship
ship status
ship diff --stat
ship commit -m "feat: add language switcher"
ship commit --amend
ship push -m "修复侧栏滚动边界"
ship push -u -m "feat: publish feature branch"
```

All write commands print a compact 1-line summary by default (`-v` prints full Git output):

```text
[ship/main] pushed a1b2c3d -> origin/main "feat: add language switcher" · clean
```

## CLI Reference

- `ship` / `ship tui` — Open the live interactive TUI for the current repository
- `ship open [--split right|below|left|above] [--ratio 30] [--focus]` — Open `ship` in Rex (auto-stacks below `pace` when present)
- `ship status [--limit 8] [--json]` — Branch, upstream, ahead/behind, dirty files, and recent commit subjects
- `ship diff [--stat] [--staged] [paths...]` — Budget-capped diff (with truncation notice) or `--stat` overview
- `ship commit [-m "msg"] [-b "body"] [--amend] [--staged] [--allow-secrets] [--lang=...] [-v] [paths...]` — Stage and commit/amend
- `ship push [-m "msg"] [-b "body"] [-u] [--amend] [--staged] [--allow-secrets] [--lang=...] [-v] [paths...]` — Stage, commit/amend if dirty, and push
- `ship lang [auto|简体中文|English|...]` — View or set the repository's manual commit language
- `ship mcp` — Run the built-in stdio MCP server (`ship_status`, `ship_diff`, `ship_commit`, `ship_push`, `ship_open`)
- `ship install-skill [dir]` — Install `SKILL.md` for coding agents

## Safety Guardrail

Before committing, `ship` scans staged non-deleted files and blocks accidental commits of common secret files (`.env`, `.env.*`, `*.key`, `*.pem`, `id_rsa`, `credentials.json`, `.npmrc`, etc.; `.env.example`/templates and deletions are allowed) or files larger than 10 MB, unstaging blocked files cleanly. Pass `--allow-secrets` (or `--force`) to override intentionally.

## Live TUI

- **Clickable toolbar**: click **Commit** (`c`), **Push** (`p`), or the language pill **`Lang: Auto`** (`l`) to cycle `Auto` -> `中文` -> `EN` (remembered per repository).
- **Real-time agent sync**: watches `~/.ship/state.json` and `.git` via `fsnotify` so agent commits, amends, and pushes appear live with an `AGENT` badge, spinner, commit hash, and subject.
- **Smooth scrolling**: mouse wheel (2 lines/tick) and `j`/`k`, `ctrl+u`/`ctrl+d`, `g`/`G` with a thin vertical scrollbar.

## Manual LLM Configuration

Only needed when clicking **Commit** / **Push** in the TUI or running `ship commit` / `ship push` without `-m`.

Configure `~/.ship/config.json`:

```json
{
  "commit_language": "auto",
  "commit_languages": ["auto", "简体中文", "English"],
  "base_url": "https://api.openai.com/v1",
  "api_key": "your-key",
  "model": "your-model",
  "thinking": "disabled",
  "reasoning_effort": "low",
  "fallback": {
    "base_url": "https://backup.example.com/v1",
    "api_key": "backup-key",
    "model": "backup-model"
  }
}
```

- `auto` injects recent commit subjects into the prompt so manual commits automatically match the repository's language and convention.
- Environment overrides: `SHIP_HOME`, `SHIP_BASE_URL`, `SHIP_API_KEY`, `SHIP_MODEL`, `SHIP_COMMIT_LANGUAGE`.
- Connection errors, timeouts, HTTP 402/408, and 5xx automatically fall back once to `fallback` when configured.

## Development

```sh
go test -race ./...
./install.sh
```
