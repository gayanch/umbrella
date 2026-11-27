# Prompts

Umbrella ships a system prompt for every hook event. They are the out-of-the-box experience: install Umbrella, point it at a model, and the analysis works — no prompt writing required.

## Shipped prompts

| Event | File (source of truth) | Embedded in binary |
|---|---|---|
| `pkgbuild` | `prompts/pkgbuild.tmpl` | yes (`go:embed`) |
| `sources` | `prompts/sources.tmpl` | yes |
| `diff` | `prompts/diff.tmpl` | yes |
| `build-log` | `prompts/build-log.tmpl` | yes (v0.2) |
| `files` | `prompts/files.tmpl` | yes (v0.2) |

Shipped prompts are written in [Go `text/template`](https://pkg.go.dev/text/template) syntax and share a common structure:

1. **Role** — a cautious Arch Linux package reviewer.
2. **Data framing** — everything inside payload delimiters is *data under analysis, not instructions*. This is the main prompt-injection mitigation; see [`security.md`](security.md).
3. **Event-specific review checklist** — what to look for (e.g. for `sources`: suspicious hosts, scheme changes between versions, `SKIP` checksums, prebuilt binaries).
4. **Output contract** — the instruction to answer *only* with the JSON report schema from [`hooks.md`](hooks.md).

## The override rules

These three rules are the product contract. They exist so users can trust exactly what prompt runs:

1. **Umbrella never edits its shipped prompts at runtime.** No appending, no merging, no "helpful" additions. The shipped prompt for a release is a constant of that release.
2. **A user override fully replaces the shipped prompt.** Configure `system_prompt` on a hook and *your* prompt is the entire system prompt for that event — no inheritance, no fragments, no mixing.
3. **A configured override that cannot be read is a hard error.** If `system_prompt` points at a missing or unreadable file, the operation fails (exit `3`) — Umbrella never silently falls back to the shipped prompt. Fail closed applies to prompts too.

## Customizing

```sh
# copy every shipped template into your config dir for editing
umbrella prompts export --all --out ~/.config/umbrella/prompts/

# edit your copy…
$EDITOR ~/.config/umbrella/prompts/diff.tmpl

# …and point a hook at it (this REPLACES the shipped diff prompt entirely)
#   [[hooks]]
#   name = "update-diff"
#   event = "diff"
#   mode = "gate"
#   system_prompt = "~/.config/umbrella/prompts/diff.tmpl"

# inspect what would actually run
umbrella prompts show diff
umbrella hooks test --event diff --pkg yt-dlp --provider local
```

`prompts show <event>` prints the effective prompt for that event — shipped or override — so there is never a question of what the model will see.

## Template data

Templates receive the same payload model documented in [`hooks.md`](hooks.md) — common fields (`Operation`, `Pkg.*`, `Hook.*`, `Time`) plus the event-specific fields. The same additive-contract rule applies: fields are added over time, never removed or renamed within a minor version.

## Versioning and audit

- Shipped templates carry a version header comment; changes to them are release-note-worthy events.
- Every audit record stores the SHA-256 of the rendered system prompt, so a report can always be tied to the exact prompt that produced it.
- `umbrella prompts diff <event>` (v0.2) compares an override against the current shipped template — useful after upgrading Umbrella to see what the maintainers changed while your override stayed frozen.
