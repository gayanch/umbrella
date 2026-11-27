# Agents.md

Guidance for AI coding agents (and human contributors) working in this repository.

## What this project is

**Umbrella** is an AUR helper for Arch Linux, written in Go and distributed as a single static binary. It manages **only AUR packages** — install, update, remove, search, info. Repository packages remain pacman's job; they are touched only as build dependencies.

Its differentiating feature is **analysis hooks**: user-configurable checks that run automatically during package operations. A hook sends package material (PKGBUILD, source metadata, version diffs, later: build logs, file lists) to any **OpenAI-compatible** endpoint the user points it at, validates the structured report that comes back, and applies it — report it, warn, or block the operation.

The project is in **design phase**: documentation is the source of truth, and implementation lands milestone by milestone per `docs/roadmap.md`.

## Read this first

1. `README.md` — what Umbrella is and is not
2. `docs/architecture.md` — components, pipeline, state layout
3. `docs/hooks.md` — the hook engine: events, payloads, report schema, gating
4. `docs/prompts.md` — shipped prompts and the override rules
5. `docs/decisions.md` — why the design looks the way it does (check before proposing changes)

## Ground rules

1. **All documentation lives in `docs/`.** The repository root has exactly two Markdown files: this one and `README.md`, the GitHub project front page, which links into `docs/`. Never create `CHANGELOG.md` or any other docs at the root — add them under `docs/` and link them from `README.md`.
2. **Shipped prompts are release constants.** Files under `prompts/` are embedded into the binary and are never edited, appended to, or merged at runtime; user overrides replace them wholesale. Changing a shipped template is a release-level event: bump its version header and update `docs/prompts.md`.
3. **Fail closed.** Where a hook can stop an operation, endpoint errors, timeouts, and invalid output must abort the operation — never skip the check. Bypasses exist only as explicit, loud CLI flags and are written to the audit log. Never add a code path that weakens this silently.
4. **AUR only.** Do not add repository-package management. Repo packages may be installed solely as dependencies, in one batched `pacman -S --needed`, and never as explicit targets. Never run makepkg as root; `sudo` is for pacman installs only.
5. **Single static binary.** Pure Go, `CGO_ENABLED=0`. Stdlib-first; keep the dependency tree small and pure-Go. No telemetry, and no network access beyond: AUR RPC, the configured analysis endpoint(s), and whatever makepkg itself fetches.
6. **User-facing surfaces are documented in the same change.** Any change to config schema, CLI flags/exit codes, hook events, payload fields, or the report schema updates the matching page in `docs/` in the same commit.
7. **Payload and report contracts are additive.** Fields exposed to prompt templates and the report schema may gain fields, never lose or rename them, within a minor version.

## Planned repository layout

```
Agents.md            ← this file (the only root-level doc)
docs/                ← all project documentation
prompts/             ← shipped prompt templates (go:embed), source of truth
cmd/umbrella/        ← main entrypoint (thin)
internal/
  cli/               ← command wiring only; logic lives below
  aur/               ← AUR RPC v5 client, metadata types
  vcs/               ← git clone/pull of AUR package repos
  srcinfo/           ← .SRCINFO parser
  deps/              ← repo/AUR dependency split, topo sort
  build/             ← makepkg orchestration, log capture
  pkg/               ← package archive inspection
  hook/              ← hook engine: events, payloads, validation, gating
  llm/               ← OpenAI-compatible Chat Completions client
  prompts/           ← rendering + hashing of templates
  config/            ← config discovery, parsing, validation
  store/             ← state: install records, snapshots, audit reports
  ui/                ← output rendering
testdata/            ← sample PKGBUILDs for hooks test / golden tests
```

Create directories as features land; don't scaffold empty packages.

## Commands

```sh
CGO_ENABLED=0 go build ./cmd/umbrella   # build (static, always CGO_ENABLED=0)
go test ./...                           # tests
go vet ./...                            # vet
gofmt -l .                              # formatting check (run gofmt -w to fix)
```

Integration tests that need real pacman/makepkg/AUR run only with `UMBRELLA_E2E=1` — never wire them into default test runs. For manual testing, prefer `umbrella hooks test --file testdata/PKGBUILD` and `umbrella install <pkg> --dry-run`.

## Conventions

- Thin `cmd/` and `internal/cli/`; real logic in domain packages.
- Errors: wrap with `%w`, return, never panic in library code; `context.Context` flows through anything network- or process-touching.
- Tests: table-driven where sensible; golden files for payload rendering; `httptest` fake endpoint for hook-engine behavior.
- Config, CLI, hook events, payload fields, and the report schema are user-facing contracts — treat changes to them as API changes (docs + changelog-worthy).

## Security-sensitive code

Touching any of these requires extra care and tests:

- Gate-mode outcome logic in `internal/hook` (fail-closed paths especially)
- Report schema validation
- Prompt selection (override must fully replace; missing override must hard-error)
- Anything that builds shell/pacman commands (injection into flags/args)
- Bypass flag handling (`--no-hooks`, `--skip-hook`, `--force`) — must always be loud and audited

## Definition of done

- `go test ./...`, `go vet ./...` clean, `gofmt` clean
- User-facing behavior documented in `docs/` (same commit)
- Fail-closed behavior preserved for gate hooks
- No new dependencies without justification in the PR description

## Commit style

Conventional Commits (`feat:`, `fix:`, `docs:`, `refactor:`, `test:`, `chore:`). Keep commits scoped; a docs change and the code it documents belong in the same commit.
