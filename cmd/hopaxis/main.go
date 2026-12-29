// HopAxis is distributed as one executable with two independent runtime roles.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/Loong1996/HopAxis/v2/internal/cli"
	"github.com/Loong1996/HopAxis/v2/internal/updater"
)

var version = "dev"

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if e := cli.Run(ctx, version, os.Args[1:]); e != nil && !errors.Is(e, flag.ErrHelp) {
		if errors.Is(e, updater.ErrRestart) && updater.Managed() {
			os.Exit(updater.ExitCode())
		}
		fmt.Fprintln(os.Stderr, "hopaxis:", e)
		os.Exit(1)
	}
}
