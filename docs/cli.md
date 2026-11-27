# CLI reference

Target CLI for v0.1 (features tagged **v0.2** land later — see [`roadmap.md`](roadmap.md)).

```
umbrella [global flags] <command> [flags] <args>
```

## Global flags

| Flag | Description |
|---|---|
| `--config PATH` | Config file (default: `$UMBRELLA_CONFIG`, else `~/.config/umbrella/config.toml`) |
| `-y, --yes` | Answer interactive confirmations with yes (including gate-warn prompts) |
| `--no-color` | Disable color (also honors `NO_COLOR`) |
| `-v, --verbose` | More output (expanded hook findings on pass results, request/response metadata, payload assembly) |
| `-q, --quiet` | Only errors and final results |
| `--version` | Print version and exit |

## Commands

### Package operations

```
umbrella install [flags] <pkg>...
umbrella update  [flags] [<pkg>...]        # default: all packages installed by umbrella
umbrella remove  [flags] <pkg>...
umbrella search  [--sort votes|name|popularity] <query>
umbrella info    <pkg>...
umbrella list    [--outdated] [--managed] [--foreign]
```

Shared flags for `install` / `update`:

| Flag | Description |
|---|---|
| `--dry-run` | Resolve, fetch, run hooks, print reports — do not build or install |
| `--strict` | Escalate advisory hooks to gate for this run |
| `--no-hooks` | Skip all hooks for this run (prominent banner + audit record) |
| `--skip-hook NAME` | Skip one hook (repeatable) |
| `--force` | Do not abort on gate `warn` verdicts; `block` still aborts |
| `--clean` | Force a fresh clone/build dir instead of reusing the cache |

`update` flags:

| Flag | Description |
|---|---|
| `--all-foreign` | Also include foreign packages not installed by umbrella (detected via pacman) |

`remove` flags:

| Flag | Description |
|---|---|
| `--orphans` | Remove unneeded dependencies that umbrella pulled in |
| `--forget` | Also drop umbrella's install record and snapshot for the package |

Notes:

- `install` refuses names that resolve to repository packages — Umbrella is AUR-only; use `pacman -S` for those.
- Dependency packages (AUR and repo) are handled automatically; AUR dependencies go through the full hook pipeline.
- `remove` fires no hooks; it is a pacman operation plus state cleanup.

### Hook management

```
umbrella hooks list
umbrella hooks test --event <event> (--pkg <pkg> | --file <PKGBUILD>) [--provider NAME] [--mode advisory|gate]
umbrella hooks history [--pkg P] [--event E] [--hook H] [--limit N]      # v0.2
```

`hooks test` renders the payload, calls the provider, prints the report — the safe way to develop hooks and custom prompts without touching a real install.

### Prompts

```
umbrella prompts list
umbrella prompts show <event>
umbrella prompts export <event> [--all] [--out DIR]     # copy shipped templates out for editing
```

See [`prompts.md`](prompts.md) for the override rules.

### Maintenance

```
umbrella config path | validate
umbrella cache dir | clean [--aur] [--build]
umbrella doctor
```

`doctor` verifies: git / makepkg / pacman / sudo availability, config validity, state and cache writability, AUR RPC reachability, and that every configured provider answers (a `GET /models` probe).

## Environment variables

| Variable | Purpose |
|---|---|
| `UMBRELLA_CONFIG` | Config file path |
| `UMBRELLA_CACHE_DIR` | Override `~/.cache/umbrella` |
| `UMBRELLA_STATE_DIR` | Override `~/.local/state/umbrella` |
| `NO_COLOR` | Disable color (standard) |
| *(per provider)* | `api_key_env` names a variable holding the provider's API key, e.g. `OPENAI_API_KEY` |

## Exit codes

| Code | Meaning |
|---|---|
| `0` | Success |
| `1` | General runtime error |
| `2` | Blocked by a gate hook verdict, or user declined a gate-warn confirmation |
| `3` | Invalid configuration |
| `4` | Hook execution failure while gating (endpoint unreachable, timeout, invalid report) |
| `5` | Build failure (makepkg exited non-zero) |
| `6` | Unresolvable dependencies |
| `130` | Interrupted (SIGINT) |

Scripts should treat `2` and `4` as "Umbrella stopped itself on purpose" — distinct from an ordinary failure.
