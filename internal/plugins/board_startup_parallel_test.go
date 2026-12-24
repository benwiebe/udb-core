package plugins

import (
	"context"
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-plugin-library/types"
)

type startupTestBoard struct {
	fakeBoard
	entered chan struct{}
	release <-chan struct{}
	closed  chan struct{}
}

func (b *startupTestBoard) Init(context.Context, json.RawMessage, types.Datasource, types.BoardDimensions) error {
	close(b.entered)
	if b.release != nil {
		<-b.release
	}
	return nil
}
func (b *startupTestBoard) Close() error { close(b.closed); return nil }

func TestStartupPreparesOtherBoardsWhileOneIgnoresDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		slow := &startupTestBoard{entered: make(chan struct{}), release: release, closed: make(chan struct{})}
		fast := &startupTestBoard{entered: make(chan struct{}), closed: make(chan struct{})}
		group := &BoardInitializations{}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		done := make(chan []BoardEntry, 1)
		go func() {
			done <- InitBoardsWithContext(ctx, group, []BoardEntry{{Board: slow}, {Board: fast}}, types.BoardDimensions{Width: 64, Height: 32}, "", nil, nil)
		}()
		<-slow.entered
		<-fast.entered
		got := <-done
		if len(got) != 1 || got[0].Board != fast {
			t.Fatalf("expected usable board before slow initialization returned: %+v", got)
		}
		select {
		case <-slow.closed:
			t.Fatal("closed slow board during Init")
		default:
		}
		close(release)
		group.Wait(context.Background())
		select {
		case <-slow.closed:
		default:
			t.Fatal("late successful board was not closed")
		}
	})
}

type slowStartupAlert struct {
	runtimeTestAlert
	entered chan struct{}
	release chan struct{}
	closed  chan struct{}
}

func (b *slowStartupAlert) Init(context.Context, json.RawMessage, types.BoardDimensions) error {
	close(b.entered)
	<-b.release
	return nil
}
func (b *slowStartupAlert) Close() error { close(b.closed); return nil }
func TestAlertInitializationDeadlineClosesLateSuccess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		board := &slowStartupAlert{entered: make(chan struct{}), release: make(chan struct{}), closed: make(chan struct{})}
		plugin := &runtimeTestPlugin{alerts: map[string]types.AlertBoardFactory{"alert": func() types.AlertBoard { return board }}}
		group := &BoardInitializations{}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := LoadAlertBoardsWithContext(ctx, group, PluginData{ById: PluginMap{"p": plugin}}, []config.AlertBoardConfig{{Plugin: "p", BoardID: "alert", Datasource: "feed"}}, map[string]types.Datasource{"feed": &runtimeTestSource{}}, types.BoardDimensions{Width: 64, Height: 32}, "", nil)
			done <- err
		}()
		<-board.entered
		if err := <-done; err == nil {
			t.Fatal("slow alert exceeded deadline without error")
		}
		select {
		case <-board.closed:
			t.Fatal("alert closed during Init")
		default:
		}
		close(board.release)
		group.Wait(context.Background())
		select {
		case <-board.closed:
		default:
			t.Fatal("late alert was not closed")
		}
	})
}
