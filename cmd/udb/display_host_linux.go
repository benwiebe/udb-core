package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/benwiebe/udb-core/internal/launch"
)

// launchDisplayHost starts the trusted display executable for hardware setup. The
// caller owns the child even if it started but failed to report readiness.
func launchDisplayHost(ctx context.Context, id launch.Identity, workerPath string, socket *os.File) (*launch.Child, error) {
	defer socket.Close()
	readyRead, readyWrite, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer readyRead.Close()
	defer readyWrite.Close()

	account, err := json.Marshal(id)
	if err != nil {
		return nil, err
	}
	worker := exec.Command(workerPath, launch.ElevatedArgument, string(account))
	worker.Env = []string{}
	worker.ExtraFiles = []*os.File{socket, readyWrite}
	worker.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c, err := launch.StartChild(worker)
	socket.Close()
	readyWrite.Close()
	if err != nil {
		return nil, fmt.Errorf("start display host: %w", err)
	}
	if err := awaitHostReady(ctx, readyRead); err != nil {
		return c, fmt.Errorf("display host did not finish startup: %w", err)
	}
	return c, nil
}

func awaitHostReady(ctx context.Context, pipe *os.File) error {
	if err := pipe.SetReadDeadline(time.Now().Add(readyTimeout)); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { pipe.Close() })
	defer stop()
	var status [1]byte
	if _, err := io.ReadFull(pipe, status[:]); err != nil {
		return err
	}
	if status[0] != launch.DisplayReady {
		return errors.New("invalid display host readiness reply")
	}
	return nil
}
