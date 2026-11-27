# Umbrella

> An AUR helper that reads before it builds.

Umbrella is an AUR helper for Arch Linux with a twist: before it builds anything, it puts analysis in the loop — automatically.

- **AUR only.** Umbrella installs, updates, removes, searches and inspects AUR packages. Repository packages remain pacman's business; they are pulled in only as dependencies of AUR builds, through pacman, exactly as `makepkg` would.
- **Analysis hooks.** You define hooks that run automatically at fixed points of every operation: PKGBUILD review, source-origin analysis, version-diff review, and later build-log / package-file review. No wrapper scripts, no remembering to check.
- **Bring your own brain.** Hooks talk to any OpenAI-compatible endpoint — OpenAI, OpenRouter, Groq, or a local Ollama / llama.cpp / LM Studio / vLLM server. You point Umbrella at it. Umbrella itself ships no credentials and phones nowhere.
- **Shipped system prompts, fully overridable.** Umbrella embeds sensible default prompts for every analysis point. You never have to write one — and if you do, your prompt **replaces** the shipped one entirely. Umbrella never edits, appends to, or merges its shipped prompts.
- **One binary.** A static Go build with no runtime dependencies beyond `git`, `makepkg`, `pacman` and `sudo` — which an AUR workflow needs anyway.

## The problem it solves

Every AUR install executes arbitrary shell as your user, and every AUR update can quietly change what gets built. Most users skim the PKGBUILD at best; nobody diffs every update. Umbrella makes *having something read it first* the default path: hooks run on every install and update, produce a structured report (findings, risk, verdict), and — when you enable gate mode — refuse to continue when the analysis says stop. Every report is recorded locally for audit.

## Quick start

> **Status:** v0.1 released — [`v0.1.0`](https://github.com/gayanch/umbrella/releases) ships prebuilt binaries (amd64 + arm64), built automatically by CI on release tags. See [`roadmap.md`](docs/roadmap.md) for what exists when.

```sh
# 1. Get the binary: download a release tarball from GitHub Releases,
#    or build from source
CGO_ENABLED=0 go build -o ~/.local/bin/umbrella ./cmd/umbrella

# 2. Check your environment (git, makepkg, pacman, config, endpoint reachability)
umbrella doctor

# 3. Point Umbrella at any OpenAI-compatible endpoint — config.sample.toml in the
#    project root is a starting point
mkdir -p ~/.config/umbrella
cp config.sample.toml ~/.config/umbrella/config.toml
$EDITOR ~/.config/umbrella/config.toml
```

```toml
# ~/.config/umbrella/config.toml
default_provider = "local"

[providers.local]
base_url = "http://127.0.0.1:11434/v1"   # Ollama serves OpenAI-compatible /v1
model    = "qwen2.5-coder:14b"

[[hooks]]
name  = "pkgbuild-review"
event = "pkgbuild"
mode  = "gate"        # advisory = report only, gate = can stop the operation
```

```sh
# 4. Install something — hooks run automatically, reports are printed, then built
umbrella install yt-dlp
```

## Documentation

| Document | Contents |
|---|---|
| [`architecture.md`](docs/architecture.md) | Components, install pipeline, state layout, external tools |
| [`cli.md`](docs/cli.md) | Command reference, flags, environment variables, exit codes |
| [`configuration.md`](docs/configuration.md) | Config file reference: providers, hooks, build options |
| [`hooks.md`](docs/hooks.md) | The hook engine: events, payloads, report schema, gating rules |
| [`prompts.md`](docs/prompts.md) | Shipped prompts and the override rules |
| [`security.md`](docs/security.md) | Threat model, prompt-injection reality, privacy, limitations |
| [`roadmap.md`](docs/roadmap.md) | Milestones and non-goals |
| [`development.md`](docs/development.md) | Building, testing, releasing |
| [`decisions.md`](docs/decisions.md) | Key design decisions and their rationale |

## Why "Umbrella"?

It stands over the build process and takes the hit before you do.
