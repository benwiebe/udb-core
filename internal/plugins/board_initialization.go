package plugins

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/benwiebe/udb-plugin-library/types"
)

// BoardInitializations tracks calls that outlive a cancelled initialization.
// Late successful initializations are closed only after Init has returned.
type BoardInitializations struct {
	mu      sync.Mutex
	pending map[chan struct{}]struct{}
}

func (g *BoardInitializations) Run(ctx context.Context, board any, initialize func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	finished := make(chan struct{})
	g.mu.Lock()
	if g.pending == nil {
		g.pending = make(map[chan struct{}]struct{})
	}
	g.pending[finished] = struct{}{}
	g.mu.Unlock()
	result := make(chan error, 1)
	accepted := make(chan bool, 1)
	go func() {
		defer func() { g.mu.Lock(); delete(g.pending, finished); close(finished); g.mu.Unlock() }()
		err := ctx.Err()
		if err == nil {
			err = initialize()
		}
		result <- err
		if !<-accepted && err == nil {
			if closer, ok := board.(types.BoardCloser); ok {
				if err := closer.Close(); err != nil {
					slog.Warn("late board cleanup failed")
				}
			}
		}
	}()
	select {
	case err := <-result:
		if cause := ctx.Err(); cause != nil {
			accepted <- false
			return cause
		}
		accepted <- true
		return err
	case <-ctx.Done():
		accepted <- false
		return ctx.Err()
	}
}

// Wait waits for abandoned initialization and its cleanup within ctx's budget.
func (g *BoardInitializations) Wait(ctx context.Context) {
	for {
		g.mu.Lock()
		var pending <-chan struct{}
		for done := range g.pending {
			pending = done
			break
		}
		g.mu.Unlock()
		if pending == nil {
			return
		}
		select {
		case <-pending:
		case <-ctx.Done():
			slog.Error("board initialization cleanup timed out", "err", ctx.Err())
			return
		}
	}
}

// Close retires initialized instances that were never transferred to a plan.
// It does not wait for plugin cleanup and tracks it for shutdown.
func (g *BoardInitializations) Close(closers []types.BoardCloser) {
	if len(closers) == 0 {
		return
	}
	batch := make([]<-chan struct{}, 0, len(closers))
	for _, closer := range closers {
		done := make(chan struct{})
		g.mu.Lock()
		if g.pending == nil {
			g.pending = make(map[chan struct{}]struct{})
		}
		g.pending[done] = struct{}{}
		g.mu.Unlock()
		batch = append(batch, done)
		go func() {
			defer func() { g.mu.Lock(); delete(g.pending, done); close(done); g.mu.Unlock() }()
			if err := closer.Close(); err != nil {
				slog.Error("board cleanup incomplete")
			}
		}()
	}
	go func() {
		timer := time.NewTimer(10 * time.Second)
		defer timer.Stop()
		for _, done := range batch {
			select {
			case <-done:
			case <-timer.C:
				slog.Error("candidate board cleanup timed out; cleanup may still be running")
				return
			}
		}
	}()
}
