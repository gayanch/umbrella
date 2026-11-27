// Package cli wires the umbrella command line (docs/cli.md): global
// flags, command dispatch and exit codes. Handlers live in commands.go
// and stay thin — real behavior lives in the internal modules.
package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
)

// version is stamped at build time by GoReleaser (.goreleaser.yaml), which
// injects the release version via
// -ldflags "-X github.com/gayanch/umbrella/internal/cli.version={{ .Version }}"
// (tag without the "v" prefix). The default is the source-tree fallback for
// plain `go build`s.
var version = "dev"

// globalFlags mirrors the global flags in docs/cli.md.
type globalFlags struct {
	config  string
	yes     bool
	noColor bool
	verbose bool
	quiet   bool
}

// handler implements one command.
type handler func(e *env, args []string) int

// commands maps top-level command names to handlers and usage lines.
var commands = map[string]struct {
	line    string
	handler handler
}{
	"install": {"install [flags] <pkg>...", cmdInstall},
	"update":  {"update [flags] [<pkg>...]", cmdUpdate},
	"remove":  {"remove [flags] <pkg>...", cmdRemove},
	"search":  {"search [--sort votes|name|popularity] <query>", cmdSearch},
	"info":    {"info <pkg>...", cmdInfo},
	"list":    {"list [--outdated] [--managed] [--foreign]", cmdList},

	"hooks":   {"hooks list | test --event <event> (--pkg <pkg> | --file <PKGBUILD>)", cmdHooks},
	"prompts": {"prompts list | show <event> | export <event> [--all] [--out DIR]", cmdPrompts},

	"config": {"config path | validate", cmdConfig},
	"cache":  {"cache dir | clean [--aur] [--build]", cmdCache},
	"doctor": {"doctor", cmdDoctor},
}

// Run parses global flags, dispatches the command, and returns the process
// exit code, with a fresh background context. args is everything after the
// program name; out/errOut are the process streams (buffers in tests).
func Run(args []string, out, errOut io.Writer) int {
	return RunCtx(context.Background(), args, out, errOut)
}

// RunCtx is Run with a caller-supplied context (signals in main, or
// cancellation in tests).
func RunCtx(ctx context.Context, args []string, out, errOut io.Writer) int {
	g := &globalFlags{}
	versionFlag := false

	fs := flag.NewFlagSet("umbrella", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Usage = func() { usage(errOut) }

	fs.StringVar(&g.config, "config", "", "config file (default: $UMBRELLA_CONFIG, else ~/.config/umbrella/config.toml)")
	fs.BoolVar(&g.yes, "yes", false, "answer interactive confirmations with yes")
	fs.BoolVar(&g.yes, "y", false, "shorthand for --yes")
	fs.BoolVar(&g.noColor, "no-color", false, "disable color (also honors NO_COLOR)")
	fs.BoolVar(&g.verbose, "verbose", false, "more output (request/response metadata, payload assembly)")
	fs.BoolVar(&g.verbose, "v", false, "shorthand for --verbose")
	fs.BoolVar(&g.quiet, "quiet", false, "only errors and final results")
	fs.BoolVar(&g.quiet, "q", false, "shorthand for --quiet")
	fs.BoolVar(&versionFlag, "version", false, "print version and exit")

	if err := fs.Parse(args); err != nil {
		return ExitError
	}

	// --version short-circuits before any command dispatch or config handling.
	if versionFlag {
		fmt.Fprintf(out, "umbrella %s\n", version)
		return ExitOK
	}

	rest := fs.Args()
	if len(rest) == 0 {
		fmt.Fprint(errOut, "umbrella: no command given\n\n")
		usage(errOut)
		return ExitError
	}

	cmd, rest := rest[0], rest[1:]
	c, ok := commands[cmd]
	if !ok {
		fmt.Fprintf(errOut, "umbrella: unknown command %q\n\n", cmd)
		usage(errOut)
		return ExitError
	}

	e := &env{ctx: ctx, globals: g, out: out, errOut: errOut, in: stdin}
	return c.handler(e, rest)
}

func usage(out io.Writer) {
	fmt.Fprintf(out, `umbrella %s — an AUR helper that reads before it builds

Usage: umbrella [global flags] <command> [flags] <args>

Commands:
`, version)
	for _, line := range orderedUsage() {
		fmt.Fprintf(out, "  %s\n", line)
	}
	fmt.Fprint(out, `
Run "umbrella <command> -h" for command help.
Documentation: docs/ in the source tree.
`)
}
