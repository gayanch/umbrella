# Roadmap

## v0.1 — MVP

- Resolver, AUR git fetch, `.SRCINFO` parsing, dependency split (repo vs AUR) with topo-sorted AUR dependency installs
- `install`, `update`, `remove`, `search`, `info`, `list`
- Hook engine with events: `pkgbuild`, `sources`, `diff`
- Advisory and gate modes, fail-closed behavior, `--strict`, `--no-hooks`, `--skip-hook`, `--dry-run`
- OpenAI-compatible provider client (`api_key` / `api_key_env`, timeouts, `json_mode`)
- Shipped prompts embedded; `prompts list/show/export`; full-override support with fail-closed validation
- State store: install records, version snapshots, audit reports
- `config validate`, `doctor`, exit codes as specified
- Single-binary releases (GoReleaser, `CGO_ENABLED=0`, amd64 + arm64)

## v0.2 — Depth

- Events: `build-log`, `files`
- Script hooks (`type = "script"`): run a user command as an additional analysis/gate step
- `hooks history` query UI over audit records
- `prompts diff` (override vs current shipped template)
- Parallel hook execution (opt-in; default stays sequential/deterministic)
- `api_key_cmd` for secret managers (`op read …`, `pass …`)
- Optional clean-chroot builds (`aur chroot`-style) for users who want a build sandbox

## v0.3 — Considered

- `umbrella explain <pkg>`: interactive Q&A about a package using the same payload machinery
- Installing from a local directory (non-AUR PKGBUILD) with mandatory re-analysis after any edit
- Shell completions, man pages
- Batch report mode: one consolidated report across a full `update` run

## Non-goals

- **Repository package management.** Umbrella is not a pacman replacement; repo packages appear only as build dependencies, installed by pacman.
- **Replacing pacman functionality** (sync, keys, repos, hooks).
- **AUR social features** (voting, comments, co-maintenance).
- **Auto-accepting its own verdicts.** Umbrella will never execute model-suggested commands or "fix" a PKGBUILD itself.
- **Telemetry.** Ever.
- **Being an antivirus.** See [`security.md`](security.md) for the honest scope of LLM-based review.

## Editing PKGBUILDs before build

Common in other helpers (`--edit`). Deliberately deferred: a user edit *after* analysis invalidates the analysis, so if this lands it must re-run hooks on the edited PKGBUILD before building. See `decisions.md` D11.
