//go:build linux || darwin

// Package launch handles the private process and socket plumbing for UDB.
package launch

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	WorkerArgument        = "--internal-display-worker"
	ElevatedArgument      = "--internal-elevated-display"
	DisplayReady     byte = 2
	stopTimeout           = 5 * time.Second
)

func SocketFiles() (*os.File, *os.File, error) {
	// Darwin does not provide SOCK_CLOEXEC. Keep fork/exec from inheriting
	// either endpoint before the close-on-exec flags are set.
	syscall.ForkLock.RLock()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err == nil {
		unix.CloseOnExec(fds[0])
		unix.CloseOnExec(fds[1])
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, nil, fmt.Errorf("create display socket: %w", err)
	}
	return os.NewFile(uintptr(fds[0]), "display client"), os.NewFile(uintptr(fds[1]), "display worker"), nil
}

type Child struct {
	cmd  *exec.Cmd
	done chan struct{}
	err  error
}

func StartChild(cmd *exec.Cmd) (*Child, error) {
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &Child{cmd: cmd, done: make(chan struct{})}
	go func() {
		c.err = cmd.Wait()
		close(c.done)
	}()
	return c, nil
}

func (c *Child) Done() <-chan struct{} { return c.done }

func (c *Child) Err() error {
	<-c.done
	return c.err
}

func (c *Child) ExitCode() int {
	<-c.done
	if c.err == nil {
		return 0
	}
	var err *exec.ExitError
	if errors.As(c.err, &err) && err.ExitCode() > 0 {
		return err.ExitCode()
	}
	return 1
}

// Terminate signals the child and allows it to finish within grace or until force closes.
func (c *Child) Terminate(grace time.Duration, force <-chan struct{}) {
	_ = c.cmd.Process.Signal(syscall.SIGTERM)
	c.waitOrKill(grace, force)
}

// Stop waits for a child whose control connection has already been closed.
func (c *Child) Stop() {
	c.waitOrKill(stopTimeout, nil)
}

func (c *Child) waitOrKill(grace time.Duration, force <-chan struct{}) {
	select {
	case <-c.done:
		return
	default:
	}
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-c.done:
		return
	case <-timer.C:
	case <-force:
	}
	_ = c.cmd.Process.Kill()
	timer.Reset(stopTimeout)
	select {
	case <-c.done:
	case <-timer.C:
		fmt.Fprintln(os.Stderr, "udb: child did not exit:", c.cmd.Path)
	}
}
