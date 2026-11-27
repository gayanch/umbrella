# Configuration

Umbrella is configured with a single TOML file. CLI flags override config values; environment variables override paths and secrets.

| Location | Purpose |
|---|---|
| `~/.config/umbrella/config.toml` | User config (default) |
| `$UMBRELLA_CONFIG` | Explicit override |
| `--config PATH` | Highest precedence |

## Full annotated example

```toml
# ── Providers ─────────────────────────────────────────────────────────
# Any endpoint that speaks the OpenAI Chat Completions API:
# OpenAI, OpenRouter, Groq, Ollama, llama.cpp server, LM Studio, vLLM, ...

default_provider = "local"

[providers.local]
base_url = "http://127.0.0.1:11434/v1"   # Ollama, llama.cpp, LM Studio, vLLM...
model    = "qwen2.5-coder:14b"
timeout  = "180s"

[providers.cloud]
base_url     = "https://api.openai.com/v1"
api_key_env  = "OPENAI_API_KEY"          # never put keys inline if avoidable
model        = "gpt-4o-mini"
temperature  = 0.2
json_mode    = true                      # ask for JSON responses when the server supports it
headers      = { "X-Custom" = "value" }  # optional extra headers for gateways

# ── Analysis engine ───────────────────────────────────────────────────
[analysis]
timeout    = "120s"    # hard cap per hook run (the effective limit is the smaller of the two)
parallel   = false     # run same-event hooks sequentially — deterministic report order
truncation = 20000     # max chars of any single payload field before truncating

# ── Build ─────────────────────────────────────────────────────────────
[build]
makepkg_flags  = ["--syncdeps", "--rmdeps", "--noconfirm"]
keep_build_dir = false

# ── Hooks ─────────────────────────────────────────────────────────────
# An ordered list; order = order of appearance. Each hook binds to exactly
# one event: pkgbuild | sources | diff | build-log (v0.2) | files (v0.2)
#
# mode: advisory (default) = report and continue
#       gate               = verdicts can stop the operation

[[hooks]]
name    = "pkgbuild-review"
event   = "pkgbuild"
provider = "local"
mode    = "advisory"

[[hooks]]
name    = "source-origin"
event   = "sources"
mode    = "gate"          # provider omitted → default_provider

[[hooks]]
name          = "update-diff"
event         = "diff"
provider      = "cloud"
mode          = "gate"
system_prompt = "~/.config/umbrella/prompts/my-diff.tmpl"   # full override, see prompts.md
```

## Reference

### Root keys

| Key | Type | Default | Description |
|---|---|---|---|
| `default_provider` | string | — | Provider used by hooks that don't name one. Required if any hook omits `provider`. |
| `providers.<name>` | table | — | Named endpoints (see below). |
| `hooks` | array of tables | `[]` | Hook definitions, in execution order. |
| `analysis.*` | table | see example | Engine-wide knobs. |
| `build.*` | table | see example | makepkg behavior. |

### Provider keys

| Key | Required | Description |
|---|---|---|
| `base_url` | yes | Base URL including `/v1`-style prefix; requests go to `<base_url>/chat/completions`. |
| `model` | yes | Model name passed to the endpoint. |
| `api_key` | no | Inline key (discouraged — prefer `api_key_env`). |
| `api_key_env` | no | Name of the environment variable holding the key. |
| `temperature` | no | Default `0.2` — low by design; analysis should be deterministic-ish. |
| `timeout` | no | Per-request timeout. Default `120s`. |
| `max_tokens` | no | Cap on response length. |
| `json_mode` | no | Send `response_format: {"type":"json_object"}` when supported. If the server rejects it, Umbrella retries without it and relies on prompt + schema validation. |
| `headers` | no | Extra HTTP headers (for gateways that need them). |

Authentication is optional — local servers typically need none.

### Hook keys

| Key | Required | Description |
|---|---|---|
| `name` | yes | Unique; used by `--skip-hook` and audit records. |
| `event` | yes | One of the event IDs (see [`hooks.md`](hooks.md)). |
| `provider` | no | Falls back to `default_provider`. |
| `mode` | no | `advisory` (default) or `gate`. |
| `system_prompt` | no | Path to a prompt file that **fully replaces** the shipped prompt for this event. Missing/unreadable file → config error (fail closed). |
| `enabled` | no | Default `true`. Disabled hooks are skipped silently. |

### Validation

`umbrella config validate` checks: unknown keys (warning), enum values, provider references resolving, `system_prompt` paths existing and readable, unique hook names, duration parsing. Invalid config → exit code `3` for every command, not just `config validate`.

## Principles

- Secrets belong in the environment, not in the config file.
- Nothing in the config can make Umbrella *less* safe by default: there is no option to auto-confirm gate blocks, and no option to make hook failures non-blocking in gate mode — only explicit per-run CLI flags can do that, and they are audited.
