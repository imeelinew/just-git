# ship

Generate a commit message, commit, and optionally push from a live clickable TUI. Written in Go with zero CGO and an OpenAI-compatible API.

## Install

```sh
./install.sh
```

Installs `ship` to `~/.local/bin/ship`.

## Configure

Create `~/.ship/config.json`:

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

- `SHIP_HOME`, `SHIP_BASE_URL`, `SHIP_API_KEY`, `SHIP_MODEL`, and `SHIP_COMMIT_LANGUAGE` override the config file.
- `auto` matches the repository's recent commit language and style. Selecting `中文` or `EN` strictly enforces that language regardless of previous commit history.
- Connection failures, timeouts, HTTP 402/408, and 5xx automatically fall back once to `fallback` when configured.

## Use

```sh
ship
```

Open the live Git panel from any directory inside a repository:

- Click **Commit** (`c`) to stage and commit all changes, or **Push** (`p`) to commit any changes and push.
- Click **`Lang: Auto`** (`l`) to cycle commit languages (`Auto` → `中文` → `EN`), remembered per repository in `~/.ship/prefs.json`.
- Scroll the file list with the mouse wheel (smooth scrolling) or `j`/`k`, `↑`/`↓`, `ctrl+u`/`ctrl+d`, `g`/`G`.
- Press `r` to refresh or `q` to quit.

One-shot commands:

```sh
ship commit [--lang=English]
ship push [--lang=简体中文] [-u]
ship lang [auto|简体中文|English]
```

## Development

```sh
go test -race ./...
./install.sh
```
