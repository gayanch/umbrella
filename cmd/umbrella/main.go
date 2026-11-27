// Command umbrella is an AUR helper that reads before it builds.
//
// cmd/umbrella is intentionally thin: argument dispatch only, with all logic
// in internal/ (see docs/development.md, project principles).
package main

import (
	"os"

	"github.com/gayanch/umbrella/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}
