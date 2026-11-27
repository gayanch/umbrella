# Hooks

Hooks are Umbrella's core feature: user-configurable analysis steps that run automatically inside package operations. Each hook sends package material to an OpenAI-compatible endpoint and gets back a structured report — findings, risk, and a verdict — which Umbrella can use to inform you, warn you, or stop the operation.

## Lifecycle

When an operation fires an **event**, the engine, for every hook bound to that event:

1. Assembles the **payload** (structured facts + raw material) for that event.
2. Renders the **system prompt** — the shipped default for the event, or the user's full override — and a user-message template containing the payload.
3. Calls the hook's **provider** (`POST <base_url>/chat/completions`).
4. Parses and validates the JSON **report** against the schema. Invalid output → hook error.
5. Applies the hook's **mode** to the verdict (outcome matrix below).
6. Writes an **audit record** to the state directory.

AUR dependency packages run through the same pipeline, so hooks cover them too.

## Events

| Event | Fires | Payload highlights | Status |
|---|---|---|---|
| `pkgbuild` | after fetch, before build | full `PKGBUILD`, `.SRCINFO`, `.INSTALL` scripts | v0.1 |
| `sources` | same stage as `pkgbuild` | declared source URLs + checksums, structured origin facts, previous version's sources | v0.1 |
| `diff` | on update, before build | unified diff of `PKGBUILD` and `.SRCINFO` vs the last installed snapshot | v0.1 |
| `build-log` | after makepkg | captured build log (tail, per `analysis.truncation`), extracted warnings | v0.2 |
| `files` | after build, before install | archive file list, `.PKGINFO`, install scripts | v0.2 |

Design intent per event:

- **pkgbuild** — the classic review: build steps, `eval`, `curl | sh`, setuid bits, writes outside `$pkgdir`, makedep surprises.
- **sources** — *where does this actually come from*: suspicious hosts, `http://` downloads, URLs that changed between versions, checksums declared as `SKIP`, prebuilt binaries where source builds are expected.
- **diff** — updates are the sneaky case: a one-line change in `source=()` between versions is exactly what nobody reads manually.

## Payload model

Every payload carries common fields plus event-specific ones. Prompt templates address these as Go template fields (e.g. `{{ .Pkg.Name }}`, `{{ .PKGBUILD }}`).

**Common (all events):**

| Field | Meaning |
|---|---|
| `Operation` | `install` or `update` |
| `Pkg.Name` | AUR package base name |
| `Pkg.Version` | Target version (`pkgver-pkgrel`, epoch prefixed if set) |
| `Pkg.PrevVersion` | Installed version, `""` on first install |
| `Pkg.Description`, `Pkg.URL`, `Pkg.Maintainer`, `Pkg.Votes`, `Pkg.OutOfDate` | AUR metadata |
| `Hook.Name`, `Hook.Event`, `Hook.Provider`, `Hook.Model` | Which hook, where it's going |
| `Time` | RFC 3339 timestamp |

**Per event:**

| Event | Fields |
|---|---|
| `pkgbuild` | `PKGBUILD` (raw), `Srcinfo` (raw), `InstallScripts` (map filename → contents) |
| `sources` | `Sources[]` (`Location`, `Protocol`, `Filename`, `Checksums[]`), `Origin` (host, https-or-not), `PrevSources[]`, `ChangedSincePrev` (bool) |
| `diff` | `Diff` (unified diff, `PKGBUILD`), `SrcinfoDiff`, `FilesChanged` (count) |
| `build-log` | `Log` (tail), `Warnings[]` (extracted lines) |
| `files` | `FileList[]`, `Pkginfo` (raw), `InstallScripts` |

**Truncation:** any single field longer than `analysis.truncation` chars is cut and an explicit `[[truncated N chars]]` marker is inserted — the model must know it is seeing a truncated view.

**Contract:** payload fields are additive within a minor version — fields may be added, never removed or renamed.

## The report (verdict schema)

Hooks must answer with JSON. Umbrella validates it; unknown fields are ignored, missing required fields make the report invalid.

```json
{
  "verdict": "warn",
  "risk": "medium",
  "summary": "PKGBUILD fetches a prebuilt binary from a personal server instead of building from source.",
  "findings": [
    {
      "severity": "high",
      "title": "Prebuilt binary over plain HTTP",
      "detail": "source() pulls app-linux-amd64.tar.gz from http://example.dev/dist/; no signature verification.",
      "evidence": "source=(\"http://example.dev/dist/app-linux-amd64.tar.gz\")",
      "recommendation": "Build from a tagged HTTPS source release and verify checksum or signature."
    }
  ],
  "notes": ["Checksums are present but protect against corruption, not upstream compromise."]
}
```

| Field | Required | Values |
|---|---|---|
| `verdict` | yes | `pass` \| `warn` \| `block` |
| `risk` | yes | `none` \| `low` \| `medium` \| `high` \| `critical` |
| `summary` | yes | One short paragraph |
| `findings[]` | yes (may be empty) | Array |
| `findings[].severity` | yes | `info` \| `low` \| `medium` \| `high` \| `critical` |
| `findings[].title` / `.detail` | yes | Short title / explanation |
| `findings[].evidence` | no | Quoted lines or URLs supporting the finding |
| `findings[].recommendation` | no | What a careful user would do |
| `notes[]` | no | Caveats, e.g. truncation or low confidence |

The **verdict is the single gating signal** — severity and risk are for humans and coloring, not for gate math. That keeps gate behavior predictable.

## Modes and outcomes

| Situation | `advisory` | `gate` |
|---|---|---|
| Report `pass` | continue | continue |
| Report `warn` | print report, continue | print report, interactive confirm |
| Report `block` | print report, continue | **abort (exit 2)** |
| Endpoint error / timeout | warning banner, continue | **abort (exit 4)** |
| Invalid report JSON | warning banner, continue | **abort (exit 4)** |
| Hook skipped via flags | banner note + audit | banner note + audit |

Notes:

- **Non-interactive runs** (no TTY, no `--yes`): a gate `warn` confirmation cannot be asked → treated as declined (abort). `--yes` is the explicit consent that changes this. `block` always aborts; only `--force` downgrades `warn`, never `block`.
- **Multiple hooks on one event:** all run, in config order (unless skipped). Worst outcome wins: `block` > confirm > `pass`; one block aborts regardless of other hooks' verdicts.
- **`--strict`** escalates advisory hooks to gate for that run.
- **Fail closed** is the rule for gate hooks: if the analysis cannot be obtained, the operation does not proceed.

## Report rendering

Compact status lines are the default: verdict, risk and finding counts. Full findings — severity, detail, evidence quotes — print for `warn` and `block` results (the decision-relevant cases) and for every result under `--verbose`, which also adds request metadata:

```
▶ hooks: pkgbuild (yt-dlp 2024.12.13)
  ✓ source-origin   [local/qwen2.5-coder:14b]   pass   risk low    0 findings
  ! pkgbuild-review [cloud/gpt-4o-mini]         warn   risk medium 2 findings
    • HIGH   Prebuilt binary over plain HTTP
             http://example.dev/dist/app-linux-amd64.tar.gz
```

## Testing hooks

```sh
# dry-run a real package through only the hook stage
umbrella install yt-dlp --dry-run

# test one hook against any PKGBUILD file, no install involved
umbrella hooks test --event pkgbuild --file ./PKGBUILD --provider local
```

`hooks test` prints the rendered payload (`--verbose`), the raw model response, and the parsed report — the development loop for hooks and custom prompts.

## Audit records

Every hook run writes `~/.local/state/umbrella/reports/<ts>-<pkg>-<event>-<hook>.json` containing: package and versions, operation, hook config snapshot, provider and model, prompt SHA-256, verdict and findings, raw response, latency, and any bypass flags in effect. Bypasses are never silent. `umbrella hooks history` (v0.2) queries these records.
