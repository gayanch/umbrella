# Architecture

Umbrella is a single static Go binary that orchestrates existing tools — `git`, `makepkg`, `pacman` — and inserts an analysis stage into the AUR package lifecycle. It never reimplements packaging logic; it sequences it, observes it, and can stop it.

## Component overview

```
                         ┌────────────────────────────────────────────┐
                         │                 umbrella                   │
   AUR RPC v5 ◄─────────►│  resolver   hook engine    prompt engine   │──► OpenAI-compatible
  (aur.archlinux.org)    │  (aur)      (hook)         (prompts)       │    endpoint(s)
                         │                                            │
                         │  vcs (git)   build (makepkg)   pkg (archive)│
                         │  deps         installer (pacman)           │
                         │  store (state)  config         ui          │
                         └───────────────┬────────────────────────────┘
                                         │
                              ~/.cache/umbrella, ~/.local/state/umbrella
```

| Module | Responsibility |
|---|---|
| `internal/aur` | AUR RPC v5 client (info, search), package metadata types |
| `internal/vcs` | git clone/pull of `https://aur.archlinux.org/<pkgbase>.git` into the cache |
| `internal/srcinfo` | `.SRCINFO` parser (pure Go) |
| `internal/deps` | Split dependencies into repo vs AUR; topo-sort AUR dependencies; track what is already satisfied |
| `internal/build` | makepkg orchestration, build-log capture |
| `internal/pkg` | Package archive inspection: file list, `.PKGINFO`, install scripts |
| `internal/hook` | Hook engine: events, payload assembly, report validation, gating, audit records |
| `internal/llm` | OpenAI-compatible Chat Completions client (hand-rolled, no SDK) |
| `internal/prompts` | Shipped prompt templates (`go:embed`), rendering, hashing |
| `internal/config` | Config discovery, parsing, validation, merge with flags/env |
| `internal/store` | Local state: install records, version snapshots, hook reports |
| `internal/ui` | Output rendering: reports, tables, diffs, colors |
| `internal/cli` | Command wiring (thin; logic lives in the modules above) |

## The install pipeline

Every AUR package install — including AUR packages pulled in as *dependencies* — runs through the same pipeline. Hook events are marked ⛨.

```
1. Resolve      AUR RPC info for each target; reject repo-package names
2. Fetch        git clone or pull the AUR package repo into the cache
3. Parse        read .SRCINFO: version, deps, sources, metadata
4. Dependencies repo deps  → one batched `sudo pacman -S --needed` before any build
                AUR deps   → recursive install; each dependency runs this pipeline
5. ⛨ Analyze I   events: pkgbuild, sources — and diff when updating
6. Build        makepkg (never as root) → package archive + captured build log
7. ⛨ Analyze II  events: build-log, files        (planned v0.2)
8. Install      sudo pacman -U <archive>
9. Record       store: install record, snapshot (PKGBUILD/.SRCINFO/sources), hook reports
```

An operation never reaches step 6 while a gate hook is unsatisfied (see [`hooks.md`](hooks.md) for the outcome matrix). `umbrella update` is the same pipeline, prefilters to packages with newer AUR versions, and always fires the `diff` event.

## Hook engine

- Hooks are declared in config as an ordered list; each hook binds to exactly one event.
- When an event fires, the engine assembles a **payload** (structured facts + raw material), renders the **system prompt** (shipped default or user override) and a user-message template containing the payload, calls the hook's provider, and validates the JSON **report** against the schema.
- Hook mode (`advisory` or `gate`) decides what a verdict does. Gate hooks fail closed: transport errors, timeouts, and invalid output abort the operation.
- Every run writes an audit record (request metadata, prompt hash, verdict, findings) to the state directory.

Details: [`hooks.md`](hooks.md). Prompt rules: [`prompts.md`](prompts.md).

## Directories

| Path | Purpose | Overridable by |
|---|---|---|
| `~/.config/umbrella/` | `config.toml`, user prompt overrides | `UMBRELLA_CONFIG` |
| `~/.cache/umbrella/aur/<pkg>/` | git clones of AUR package repos | `UMBRELLA_CACHE_DIR` |
| `~/.cache/umbrella/build/<pkg>/` | makepkg working dirs and built archives | `UMBRELLA_CACHE_DIR` |
| `~/.local/state/umbrella/` | State store (see below) | `UMBRELLA_STATE_DIR` |

State store layout (plain JSON files — inspectable, grep-able, git-able by hand if you want):

```
~/.local/state/umbrella/
├── installed.json                  # package → install record (version, date, hook outcomes)
├── snapshots/<pkg>/<version>/      # PKGBUILD, .SRCINFO, sources.json at install time
└── reports/<ts>-<pkg>-<event>-<hook>.json   # one audit record per hook run
```

Snapshots are what make the `diff` event possible on later updates. Reports are kept for audit; `umbrella cache clean` never touches state.

## External tools and network

| Tool | Used for | Privileges |
|---|---|---|
| `git` | fetch AUR package repos | user |
| `makepkg` | build packages | user, never root |
| `pacman` | query, install deps, install/remove AUR packages | `sudo` for writes only |
| AUR RPC v5 | search, info, version checks | https |
| Analysis endpoint | hook requests | https or local |

Umbrella makes no other network connections. No telemetry.

## Build and release

- Pure Go, `CGO_ENABLED=0`, cross-compiled for `linux/amd64` and `linux/arm64` with GoReleaser.
- Shipped prompts are embedded at build time from `prompts/` in the source tree.
- The LLM client is hand-rolled HTTP over `/chat/completions` — no SDK, keeping the dependency tree small and the binary static.
