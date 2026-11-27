# Design decisions

Status of all entries: **accepted** for v0.1 design. Each entry: context → decision → consequences.

## D1 — AUR only

**Context:** Helpers like yay/paru blur the line between repo and AUR operations.
**Decision:** Umbrella manages AUR packages exclusively. Repo packages are touched only as dependencies of AUR builds, in one batched `pacman -S --needed` before builds, exactly as makepkg requires.
**Consequences:** Sharp scope, simpler resolution logic, a clear answer to "why another helper": this one reads what it builds.

## D2 — Wrap makepkg and pacman, don't reimplement

**Context:** Packaging logic (checksums, dep handling, packaging scripts) is subtle and evolves.
**Decision:** build via `makepkg`, install/remove via `pacman`, query via `pacman`; Umbrella orchestrates, parses, and gates.
**Consequences:** Correctness inherits from the distro tools; Umbrella's surface stays small. Cost: dependency on the external binaries (acceptable — they define AUR workflows).

## D3 — "OpenAPI compatible" means OpenAI-compatible Chat Completions

**Context:** The requirement is that users can point the tool "anywhere they want" for analysis.
**Decision:** The only AI interface is the OpenAI **Chat Completions** API (`POST <base_url>/chat/completions`) — the de-facto standard spoken by OpenAI, OpenRouter, Groq, Ollama, llama.cpp, LM Studio, vLLM, and most gateways.
**Consequences:** One thin hand-rolled HTTP client, no SDK, maximum portability. A true OpenAPI (REST contract) description is unnecessary; if some exotic backend ever needs one, it belongs behind a new provider config, not a new protocol.

## D4 — Structured verdicts with schema validation

**Context:** Gating on free-form model text is unpredictable and untestable.
**Decision:** Hooks must return JSON matching a fixed report schema (`verdict`/`risk`/`summary`/`findings`); Umbrella validates it; invalid output is a hook error.
**Consequences:** Gate behavior is deterministic and unit-testable against a fake endpoint; models that ramble fail closed instead of being guessed at.

## D5 — Verdict is the single gate signal

**Context:** severity/risk fields invite "score-threshold" gating logic.
**Decision:** Only `verdict` gates: `block` aborts, `warn` confirms, `pass` continues. `risk` and `severity` are for humans and rendering.
**Consequences:** Predictable, explainable gate math; no hidden thresholds to tune per user.

## D6 — Advisory by default, gate opt-in, `--strict` per run

**Context:** All-gate-by-default would frustrate the first run; all-advisory would make the safety feature decorative.
**Decision:** Hooks default to `advisory`; users opt specific hooks into `gate` in config; `--strict` escalates advisory→gate for one run.
**Consequences:** Usable out of the box, strong when configured; security posture is visible in the config file rather than buried in flags.

## D7 — Fail closed for gate hooks

**Context:** An unreachable endpoint could silently turn a gate into an advisory.
**Decision:** In gate mode, transport errors, timeouts, and invalid reports abort the operation (exit `4`). Bypassing is CLI-only (`--no-hooks`, `--skip-hook`), loud, and audited. Non-interactive gate warns abort unless `--yes`.
**Consequences:** No silent degradation of safety; occasional annoyance on endpoint outages is the accepted price.

## D8 — Shipped prompts are immutable; overrides replace entirely

**Context:** Users must be able to trust exactly what prompt runs, and partial-merge schemes create confusing hybrid behavior.
**Decision:** Shipped prompts are release constants (embedded, never mutated at runtime). A user `system_prompt` **replaces** the shipped prompt wholesale; a configured-but-missing override is a hard error, never a silent fallback.
**Consequences:** Trivial to reason about ("which prompt ran?" → one file). Cost: override users don't automatically get shipped-prompt improvements — mitigated by prompt hashes in audit records and `prompts diff` in v0.2.

## D9 — Per-user XDG dirs; never root for builds

**Context:** AUR builds must not run as root; helpers that try get users hurt.
**Decision:** Config in `~/.config/umbrella`, cache in `~/.cache/umbrella`, state in `~/.local/state/umbrella` (all overridable by env). makepkg always runs as the invoking user; `sudo` only for pacman installs.
**Consequences:** Matches makepkg's own constraints and AUR helper norms; no system-wide state to clean up.

## D10 — Plain JSON state store first

**Context:** State needs: install records, version snapshots (to power `diff`), audit reports.
**Decision:** Plain JSON files under the state dir for v0.1; revisit SQLite (pure-Go driver, keeping `CGO_ENABLED=0`) only if query performance ever matters.
**Consequences:** Inspectable, grep-able, trivially backup-able. Cost: no queries at scale — `hooks history` in v0.2 scans and filters files, fine at human scale.

## D11 — PKGBUILD editing deferred

**Context:** Other helpers offer `--edit` before building.
**Decision:** Deferred past v0.1: any user edit after analysis invalidates that analysis, so editing must re-run hooks on the edited PKGBUILD. Implement only with that re-analysis guaranteed.
**Consequences:** v0.1 flow stays sound; the edit feature arrives with correct semantics or not at all.

## D12 — Small, pure-Go dependency footprint

**Context:** Single static binary is a distribution requirement.
**Decision:** `CGO_ENABLED=0` always; stdlib-first; cobra (CLI), go-toml/v2 (config), GoReleaser (release) as the only standing dependencies; LLM access is hand-rolled HTTP.
**Consequences:** Trivial cross-compilation and packaging (also trivially packagable in AUR later); no cgo toolchain surprises on CI.

## D13 — pacman deptest exit codes are data

**Context:** `pacman -T` is the local satisfier for dependency resolution. Its exit convention is surprising: it exits **127** when any target is missing, printing the missing ones on stdout; 0 means all satisfied. Other exit codes and stderr output mean the deptest itself failed.
**Decision:** Exit 127 with output is parsed as the missing-dependency answer, never an error. Any other non-zero exit, or non-empty stderr, is a hard error — the satisfier never guesses around a broken deptest (fail closed).
**Consequences:** Resolution works on real systems; a misbehaving pacman stops the operation instead of silently misclassifying dependencies. Found the hard way in the first live run.

## D14 — Pick the build artifact by name, never by recency

**Context:** `makepkg` emits several archives per PKGBUILD: split packages and — by default since makepkg 6.1 (`OPTIONS=(… debug …)`) — a `-debug` symbols package written *after* the real one. The first live install built `yay` and installed `yay-debug`, a symbols-only package with no binary, because the build directory's newest archive was picked.
**Decision:** The archive installed for a package must be named `<pkg>-<version>-<arch>`: the name matches the requested package exactly, and the remainder must be `[epoch:]pkgver-pkgrel`-shaped. The exact version is deliberately not required (VCS packages recompute it in `pkgver()`), but a hyphen in the version position — what distinguishes `-debug` and sibling splits like `<pkg>-docs` — is rejected. No matching archive is a hard error listing what was found, never a guess.
**Consequences:** Split and debug packages install the requested package; a build that produced nothing installable fails loudly instead of installing the wrong artifact. Found the hard way in live testing.

