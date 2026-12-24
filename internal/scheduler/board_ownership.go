package scheduler

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/benwiebe/udb-plugin-library/types"
)

type ownedBoard struct {
	closer types.BoardCloser
	refs   int
}

// boardOwnership counts references held by the running and pending plans.
// Its methods are called with ScheduleUpdates.mu held.
type boardOwnership struct {
	owned   map[any]*ownedBoard
	closed  map[any]bool
	cleanup *boardCleanup
}

type boardCleanup struct {
	mu      sync.Mutex
	pending map[chan struct{}]struct{}
}

func (c *boardCleanup) start(closers []types.BoardCloser) {
	if len(closers) == 0 {
		return
	}
	batch := make([]<-chan struct{}, 0, len(closers))
	for _, closer := range closers {
		done := make(chan struct{})
		c.mu.Lock()
		if c.pending == nil {
			c.pending = make(map[chan struct{}]struct{})
		}
		c.pending[done] = struct{}{}
		c.mu.Unlock()
		batch = append(batch, done)
		go func() {
			defer func() { c.mu.Lock(); delete(c.pending, done); close(done); c.mu.Unlock() }()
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
				slog.Error("board cleanup timed out; cleanup may still be running")
				return
			}
		}
	}()
}
func (c *boardCleanup) wait(ctx context.Context) {
	for {
		c.mu.Lock()
		var done <-chan struct{}
		for d := range c.pending {
			done = d
			break
		}
		c.mu.Unlock()
		if done == nil {
			return
		}
		select {
		case <-done:
		case <-ctx.Done():
			slog.Error("board cleanup incomplete", "err", ctx.Err())
			return
		}
	}
}

func planClosers(plan RotationPlan) map[any]types.BoardCloser {
	out := make(map[any]types.BoardCloser)
	if !plan.managesBoards {
		return out
	}
	for _, entry := range plan.boards {
		if entry.Instance != nil {
			if closer, ok := entry.Board.(types.BoardCloser); ok {
				out[entry.Instance] = closer
			}
		}
	}
	for _, entry := range plan.alerts {
		if entry.Binding != nil {
			if closer, ok := entry.Board.(types.BoardCloser); ok {
				out[entry.Binding] = closer
			}
		}
	}
	return out
}
func (o *boardOwnership) retain(plan RotationPlan) {
	if o.owned == nil {
		o.owned = make(map[any]*ownedBoard)
	}
	for key, closer := range planClosers(plan) {
		if o.closed[key] {
			slog.Error("attempted to reuse closed board")
			continue
		}
		ref := o.owned[key]
		if ref == nil {
			ref = &ownedBoard{closer: closer}
			o.owned[key] = ref
		}
		ref.refs++
	}
}
func (o *boardOwnership) release(plan RotationPlan) {
	var retired []types.BoardCloser
	for key := range planClosers(plan) {
		ref := o.owned[key]
		if ref == nil {
			continue
		}
		ref.refs--
		if ref.refs == 0 {
			delete(o.owned, key)
			if o.closed == nil {
				o.closed = make(map[any]bool)
			}
			o.closed[key] = true
			retired = append(retired, ref.closer)
		}
	}
	o.cleanup.start(retired)
}
