package display

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"github.com/benwiebe/udb-core/internal/display/device"
	"github.com/benwiebe/udb-core/internal/display/host"
	"github.com/benwiebe/udb-core/internal/launch"
)

// OpenSession opens the selected output in udb-display. The bootstrap socket
// can authorize one elevated startup if the ordinary worker requests it.
func OpenSession(ctx context.Context, cfg device.Config, sleep bool, bootstrap net.Conn, fatal func(error)) (ScheduledDisplay, func(), error) {
	cfg.Type = Type(cfg.Type)
	self, err := os.Executable()
	if err != nil {
		return nil, nil, err
	}
	path := strings.TrimSuffix(self, "-core") + "-display"
	conn, child, err := startWorker(path)
	if err != nil {
		return nil, nil, err
	}
	d, err := openWorker(ctx, conn, cfg, sleep, fatal)
	if err == nil {
		if bootstrap != nil {
			bootstrap.Close()
		}
		return WithSchedule(d, cfg), superviseWorker(ctx, child, d, cfg.Type, fatal), nil
	}

	conn.Close()
	child.Stop(false)
	if !errors.Is(err, host.ErrNeedsElevation) {
		return nil, nil, err
	}
	if bootstrap == nil {
		return nil, nil, fmt.Errorf("display %q requires elevated hardware setup; use sudo ./udb", cfg.Type)
	}
	if err := host.RequestWorker(bootstrap); err != nil {
		return nil, nil, fmt.Errorf("request elevated display worker: %w", err)
	}
	d, err = openWorker(ctx, bootstrap, cfg, sleep, fatal)
	if err != nil {
		return nil, nil, err
	}
	return WithSchedule(d, cfg), d.CloseDisplay, nil
}

func openWorker(ctx context.Context, conn net.Conn, cfg device.Config, sleep bool, fatal func(error)) (Display, error) {
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	return host.Open(conn, cfg, sleep, fatal)
}

func startWorker(path string) (net.Conn, *launch.Child, error) {
	clientFile, workerFile, err := launch.SocketFiles()
	if err != nil {
		return nil, nil, err
	}
	defer clientFile.Close()
	defer workerFile.Close()
	conn, err := net.FileConn(clientFile)
	if err != nil {
		return nil, nil, err
	}
	cmd := exec.Command(path, launch.WorkerArgument)
	cmd.ExtraFiles = []*os.File{workerFile}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	child, err := launch.StartChild(cmd)
	if err != nil {
		conn.Close()
		return nil, nil, fmt.Errorf("start display worker %q: %w", path, err)
	}
	return conn, child, nil
}

func superviseWorker(ctx context.Context, child *launch.Child, d Display, name string, fatal func(error)) func() {
	closing := make(chan struct{})
	go func() {
		select {
		case <-closing:
			return
		case <-ctx.Done():
			return
		case <-child.Done():
		}
		select {
		case <-closing:
		case <-ctx.Done():
		default:
			if fatal == nil {
				return
			}
			if err := child.Err(); err != nil {
				fatal(fmt.Errorf("display %q worker exited: %w", name, err))
			} else {
				fatal(fmt.Errorf("display %q worker closed unexpectedly", name))
			}
		}
	}()
	return func() {
		close(closing)
		d.CloseDisplay()
		child.Stop(false)
	}
}
