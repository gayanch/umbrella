# Development

## Prerequisites

- Go ≥ 1.27 (matching `go.mod`; check `go version`)
- An Arch Linux environment (or container/chroot) with `pacman`, `makepkg`, `git` — the integration surface is real tooling, so tests that touch it need the real thing
- For provider tests: any OpenAI-compatible endpoint; unit tests use a fake server and need none

## Setup

```sh
git clone <repo-url> umbrella && cd umbrella
go mod init github.com/<org>/umbrella   # module path TBD until the repo host is chosen
go mod tidy
```

## Build and run

```sh
CGO_ENABLED=0 go build -o umbrella ./cmd/umbrella
./umbrella --version
./umbrella doctor
```

## Testing

```sh
go test ./...
go vet ./...
gofmt -l .
```

Strategy:

- **Unit tests** for parsers (`srcinfo`), config validation, payload assembly, report-schema validation.
- **Golden tests** for payload rendering — payload shape is a user-facing contract (prompt templates), so changes must be deliberate diffs.
- **Fake endpoint** (`httptest` server speaking Chat Completions) for the hook engine: verdict outcomes, fail-closed paths, truncation, invalid-JSON handling.
- **Integration tests** (real AUR RPC / makepkg) are guarded behind `UMBRELLA_E2E=1` and never run implicitly.
- **Manual testing** should prefer `umbrella hooks test --file ./testdata/PKGBUILD` and `install --dry-run` over real installs.

CI (`.github/workflows/ci.yml`) runs `gofmt`, `go vet`, `go test -race` and a
`CGO_ENABLED=0` build of both release targets on every push and PR — unit tests
only; integration stays out of hosted CI. Releases publish automatically on
`v*` tag pushes (`.github/workflows/release.yml`). Two notes for local runs:

- Tests that shell out to real `makepkg` fail as root — Umbrella refuses to
  build as root (see `decisions.md` D9) — so run the suite as a regular user.
- The makepkg-touching tests double as live integration coverage on an Arch
  box: the fake-endpoint hook tests plus real `pacman`/`makepkg` exercised
  the full pipeline that hosted CI cannot.

## Project principles (enforced in review)

1. Thin `cmd/`, logic in `internal/`; no panics in library code; errors wrapped with `%w`; `context.Context` through everything network- or process-touching.
2. Security-relevant paths (gating, fail-closed behavior, prompt selection) get tests first — a refactor that changes gate semantics without tests is a bug.
3. User-facing surfaces (config schema, CLI, hook events, payload fields, report schema) change docs in the same commit. All docs live in `docs/` — see `Agents.md`.
4. Keep the dependency tree small and pure Go; the single static binary is a product requirement, not a nice-to-have.

## Release

- GoReleaser, `CGO_ENABLED=0`, targets `linux/amd64` and `linux/arm64`. The
  configuration lives in `.goreleaser.yaml`; it produces a `tar.gz` per target
  (binary plus the root `README.md`) and a `checksums.txt`.
- Shipped prompts are embedded from `prompts/` at build time; changes to them bump their version header and are release notes.
- Version string: GoReleaser injects the tag via `-ldflags -X` into
  `internal/cli`'s `version` var (`{{ .Version }}` = tag without the `v`
  prefix). Plain `go build`s report `dev`.

```sh
# verify locally: build all targets into dist/ without publishing
goreleaser build --snapshot --clean

# cut a release: tag and push; .github/workflows/release.yml runs GoReleaser
# and publishes the artifacts + changelog to GitHub Releases
git tag v0.1.0 && git push origin v0.1.0

# or publish manually from a machine with a GitHub origin and GITHUB_TOKEN
goreleaser release --clean
```
