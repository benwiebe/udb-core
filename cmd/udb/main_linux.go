//go:build linux

package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/benwiebe/udb-core/internal/display/host"
	"github.com/benwiebe/udb-core/internal/launch"
	"golang.org/x/sys/unix"
)

const (
	readyTimeout = 20 * time.Second
	// Allow both 10-second plugin cleanup budgets, plus management and display shutdown.
	coreShutdownGrace = 40 * time.Second
)

func main() {
	ctx, cancel := context.WithCancel(context.Background())
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	force := make(chan struct{})
	go func() {
		<-signals
		cancel()
		<-signals
		close(force)
	}()

	flags := flag.NewFlagSet("udb", flag.ExitOnError)
	runAs := flags.String("run-as", "", "unprivileged runtime account for a root-started service")
	_ = flags.Parse(os.Args[1:])
	if flags.NArg() != 0 {
		flags.Usage()
		os.Exit(2)
	}
	code, err := runLauncher(ctx, *runAs, force)
	if err != nil {
		fmt.Fprintln(os.Stderr, "udb:", err)
	}
	os.Exit(code)
}

func runLauncher(ctx context.Context, runAs string, force <-chan struct{}) (int, error) {
	id, err := launch.RuntimeIdentity(runAs)
	if err != nil {
		return 1, err
	}
	self, err := os.Executable()
	if err != nil {
		return 1, err
	}
	companion := self + "-core"
	if _, err := os.Stat(companion); err != nil {
		return 1, fmt.Errorf("find Core companion beside %s: %w", filepath.Base(self), err)
	}

	if os.Geteuid() != 0 {
		if err := unix.Exec(companion, []string{companion}, os.Environ()); err != nil {
			return 1, fmt.Errorf("start Core: %w", err)
		}
	}

	coreSocket, hostSocket, err := launch.SocketFiles()
	if err != nil {
		return 1, err
	}
	defer coreSocket.Close()
	defer hostSocket.Close()

	core := exec.Command(companion, host.CoreArgument)
	core.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Credential: id.Credential()}
	core.ExtraFiles = []*os.File{coreSocket}
	if id.User != "" {
		// Set these to the actual runtime account rather than sudo's target.
		core.Env = append(os.Environ(), "USER="+id.User, "LOGNAME="+id.User, "HOME="+id.Home)
	}
	coreChild, err := launch.StartChild(core)
	coreSocket.Close()
	if err != nil {
		return 1, fmt.Errorf("start Core: %w", err)
	}
	var displayChild *launch.Child
	defer func() {
		if displayChild != nil {
			displayChild.Stop()
		}
	}()
	defer coreChild.Terminate(coreShutdownGrace, force)

	requested, err := awaitDisplaySelection(ctx, hostSocket)
	if ctx.Err() != nil {
		return 0, nil
	}
	if err != nil {
		return 1, fmt.Errorf("wait for Core to select a display: %w", err)
	}

	var hostDone <-chan struct{}
	if requested {
		displayChild, err = launchDisplayHost(ctx, id, self+"-display", hostSocket)
		if ctx.Err() != nil {
			return 0, nil
		}
		if err != nil {
			return 1, err
		}
		hostDone = displayChild.Done()
	} else {
		hostSocket.Close()
	}
	if err := id.Drop(); err != nil {
		return 1, fmt.Errorf("supervisor: %w", err)
	}

	for {
		select {
		case <-ctx.Done():
			return 0, nil
		case <-coreChild.Done():
			return coreChild.ExitCode(), nil
		case <-hostDone:
			if displayChild.Err() != nil {
				return 1, fmt.Errorf("display host exited: %w", displayChild.Err())
			}
			// The host may finish a normal close just before Core exits.
			hostDone = nil
		}
	}
}

func awaitDisplaySelection(ctx context.Context, socket *os.File) (bool, error) {
	conn, err := net.FileConn(socket)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if err := conn.SetReadDeadline(time.Now().Add(readyTimeout)); err != nil {
		return false, err
	}
	return host.WorkerRequested(conn)
}
