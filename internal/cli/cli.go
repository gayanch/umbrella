// Package cli wires the umbrella command line: global flags, command dispatch
// and exit codes. It stays thin — real behavior lives in the internal modules
// (docs/architecture.md).
package cli

import (
	"flag"
	"fmt"
	"io"
)

// version is injected at build time via
// -ldflags "-X github.com/gayanch/umbrella/internal/cli.version=$(git describe --tags)"
// (docs/development.md). Default is the source-tree fallback.
var version = "dev"

// globalFlags mirrors the global flags in docs/cli.md.
type globalFlags struct {
	config  string
	yes     bool
	noColor bool
	verbose bool
	quiet   bool
}

// command is one top-level command in the v0.1 target surface (docs/cli.md).
// All handlers are stubs for now; they get wired as the internal modules land.
type command struct {
	name string
	line string // usage line, as shown in docs/cli.md
}

var commands = []command{
	{"install", "install [flags] <pkg>..."},
	{"update", "update [flags] [<pkg>...]"},
	{"remove", "remove [flags] <pkg>..."},
	{"search", "search [--sort votes|name|popularity] <query>"},
	{"info", "info <pkg>..."},
	{"list", "list [--outdated] [--managed] [--foreign]"},

	{"hooks", "hooks list | test | history (v0.2)"},
	{"prompts", "prompts list | show <event> | export <event>"},
	{"config", "config path | validate"},
	{"cache", "cache dir | clean [--aur] [--build]"},
	{"doctor", "doctor"},
}

func lookup(name string) *command {
	for i := range commands {
		if commands[i].name == name {
			return &commands[i]
		}
	}
	return nil
}

// Run parses global flags, dispatches the command, and returns the process
// exit code. args is everything after the program name; out/errOut are the
// process streams (os.Stdout / os.Stderr in main, buffers in tests).
func Run(args []string, out, errOut io.Writer) int {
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

	cmd, args := rest[0], rest[1:]
	if c := lookup(cmd); c == nil {
		fmt.Fprintf(errOut, "umbrella: unknown command %q\n\n", cmd)
		usage(errOut)
		return ExitError
	}

	// TODO(v0.1): replace this stub as the internal modules land
	// (resolver, hook engine, store — see docs/architecture.md).
	fmt.Fprintf(errOut, "umbrella %s: not implemented yet (see docs/roadmap.md)\n", cmd)
	return ExitError
}

func usage(out io.Writer) {
	fmt.Fprintf(out, `umbrella %s — an AUR helper that reads before it builds

Usage: umbrella [global flags] <command> [flags] <args>

Commands:
`, version)
	for _, c := range commands {
		fmt.Fprintf(out, "  %s\n", c.line)
	}
	fmt.Fprint(out, `
Run "umbrella <command> -h" for command help.
Documentation: docs/ in the source tree.
`)
}
