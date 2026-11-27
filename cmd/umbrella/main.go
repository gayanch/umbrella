// Command umbrella is an AUR helper that reads before it builds.
//
// cmd/umbrella is intentionally thin: argument dispatch and signal
// handling only, with all logic in internal/ (docs/development.md).
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/gayanch/umbrella/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	codeCh := make(chan int, 1)
	go func() {
		codeCh <- cli.RunCtx(ctx, os.Args[1:], os.Stdout, os.Stderr)
	}()

	select {
	case code := <-codeCh:
		os.Exit(code)
	case <-ctx.Done():
		// interrupted (SIGINT) — exit code 130 per docs/cli.md. Restore the
		// default handler first so a second interrupt kills immediately.
		stop()
		fmt.Fprintln(os.Stderr, "umbrella: interrupted")
		os.Exit(130)
	}
}
