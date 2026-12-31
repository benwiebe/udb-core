package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/benwiebe/udb-core/internal/display/host"
	"github.com/benwiebe/udb-core/internal/display/software"
	"github.com/benwiebe/udb-core/internal/launch"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "udb-display:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	elevated := len(args) == 2 && args[0] == launch.ElevatedArgument
	var ready func() error
	switch {
	case elevated && os.Geteuid() == 0:
		var err error
		ready, err = elevatedReady(args[1])
		if err != nil {
			return err
		}
	case !elevated && len(args) == 1 && args[0] == launch.WorkerArgument && os.Geteuid() != 0:
		ready = func() error { return nil }
	default:
		return errors.New("the display worker must be started by UDB")
	}
	conn, err := host.InheritedSocket()
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	drivers := host.Registry{
		"http": {Open: software.OpenHTTP},
		"stub": {Open: software.OpenStub},
	}
	registerHardware(drivers)
	err = host.Serve(conn, drivers, elevated, ready)
	if errors.Is(err, host.ErrNeedsElevation) {
		return nil // The caller has received an explicit request for privilege.
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}
