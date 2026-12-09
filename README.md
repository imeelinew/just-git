# just-git

Generate a commit message, commit, and optionally push. Go, Git, and an OpenAI-compatible API.

```sh
go install github.com/imeelinew/just-git/cmd/jg@latest
```

## Configure

Create `~/.config/just-git/config.json` (or `$XDG_CONFIG_HOME/just-git/config.json`):

```json
{
  "base_url": "https://api.openai.com/v1",
  "api_key": "your-key",
  "model": "your-model",
  "commit_language": "简体中文"
}
```

`JG_BASE_URL`, `JG_API_KEY`, and `JG_MODEL` override the file. The base URL must include the API version path when required. The key is optional for local servers.

Set the top-level `commit_language` to a language name such as `简体中文`, `繁體中文`, or `English`. The primary and fallback providers use the same language. Omit the setting or leave it blank to use English.

For DeepSeek or APIs supporting its thinking parameter, add `"thinking": "enabled"` or `"thinking": "disabled"` to the config. Omit it to use the provider's default. It is sent as `{"thinking":{"type":"enabled"}}` or `{"thinking":{"type":"disabled"}}`.

Set `"reasoning_effort": "low"`, `"high"`, or `"max"` for DeepSeek; other providers accept their own effort values. Omit it to use the provider's default. When `thinking` is `disabled`, no effort parameter is sent.

To configure a second provider, add a `fallback` object. The top-level settings
remain the primary provider; each provider has its own key, model, thinking, and
reasoning effort settings. Environment overrides apply only to the primary.

```json
{
  "base_url": "https://primary.example.com/v1",
  "api_key": "primary-key",
  "model": "primary-model",
  "fallback": {
    "base_url": "https://backup.example.com/v1",
    "api_key": "backup-key",
    "model": "backup-model"
  }
}
```

Every command starts with the primary provider. Connection failures (including
DNS errors and dropped connections), request timeouts, HTTP 402 (payment required), HTTP 408, and HTTP 5xx
trigger one attempt with the fallback provider. Network errors cannot reliably
distinguish a provider outage from a local connectivity problem. Authentication,
model, parameter, rate-limit errors (HTTP 429), invalid messages,
and user cancellation do not trigger fallback. Each provider gets its own
60-second timeout, so two attempts can take up to 120 seconds. If both fail, both
errors are reported and changes remain staged. Omit `fallback` or set it to `null`
to use only the primary provider.

## Use

```sh
jg
```

Open the live Git panel from any directory inside a repository. The panel
checks the working tree about every 300 ms, shows branch and ahead/behind status,
and uses Git's status colors.
Click **Commit** (`c`) to stage and
commit all changes, or **Push** (`p`) to commit any changes and push. With a
clean working tree and unpushed commits, **Push** sends existing commits.
Scroll with the mouse wheel or arrow keys. Press `r` to refresh or `q` to quit.

For one-shot commands:

```sh
jg commit
jg push
```

Both commands stage and commit all changes across the repository, including new files and deletions. `push` requires the current branch to have an upstream. Set it manually before pushing from `jg`.

Messages are short, action-oriented subjects without a prefix or body. With `简体中文`, a message might look like this:

```text
简化剪贴板状态和传输处理
```

The staged diff is sent to your configured API. Generation shows a status line and times out after 60 seconds per provider. Ignored files stay ignored. Failed generation leaves changes staged. Git errors pass through unchanged. A failed push leaves the local commit intact; retry with `git push`.

## Development

```sh
go test ./...
go build -o jg ./cmd/jg
```
