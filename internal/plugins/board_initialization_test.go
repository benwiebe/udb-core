package plugins

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type lateClosingBoard struct {
	closed chan struct{}
	closes atomic.Int32
}

func (b *lateClosingBoard) Close() error { b.closes.Add(1); close(b.closed); return nil }

func TestCancelledBoardInitializationClosesAfterInitReturns(t *testing.T) {
	var g BoardInitializations
	board := &lateClosingBoard{closed: make(chan struct{})}
	entered, release := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- g.Run(ctx, board, func() error { close(entered); <-release; return nil }) }()
	<-entered
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	select {
	case <-board.closed:
		t.Fatal("closed during initialization")
	default:
	}
	close(release)
	budget, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	g.Wait(budget)
	select {
	case <-board.closed:
	default:
		t.Fatal("late initialization was not closed")
	}
	if got := board.closes.Load(); got != 1 {
		t.Fatalf("closed %d times", got)
	}
}

func TestFailedBoardInitializationOwnsItsCleanup(t *testing.T) {
	var g BoardInitializations
	board := &lateClosingBoard{closed: make(chan struct{})}
	expected := errors.New("failed")
	if err := g.Run(context.Background(), board, func() error { return expected }); !errors.Is(err, expected) {
		t.Fatalf("got %v", err)
	}
	g.Wait(context.Background())
	if board.closes.Load() != 0 {
		t.Fatal("closed failed initialization")
	}
}
