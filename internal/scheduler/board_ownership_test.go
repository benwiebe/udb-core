package scheduler

import (
	"context"
	"image"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/benwiebe/udb-core/internal/plugins"
)

type ownedTestBoard struct {
	fakeStaticBoard
	started, release, closed chan struct{}
	closes                   atomic.Int32
}

func (b *ownedTestBoard) Render(ctx context.Context) (image.Image, error) {
	if b.started != nil {
		close(b.started)
		<-b.release
	}
	return blankImg, nil
}
func (b *ownedTestBoard) Close() error { b.closes.Add(1); close(b.closed); return nil }
func ownedEntry(b *ownedTestBoard) plugins.BoardEntry {
	e := makeEntry(b, 0)
	e.Instance = &plugins.BoardInstance{}
	return e
}
func ownedPlan(entries ...plugins.BoardEntry) RotationPlan {
	return RotationPlan{boards: entries, managesBoards: true}
}
func assertClosed(t *testing.T, b *ownedTestBoard, want bool) {
	t.Helper()
	select {
	case <-b.closed:
		if !want {
			t.Fatal("closed an owned instance")
		}
	default:
		if want {
			t.Fatal("instance was not closed")
		}
	}
}

func TestSupersededPlansKeepSharedInstancesUntilTheirLastOwner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := &ownedTestBoard{closed: make(chan struct{})}
		b := &ownedTestBoard{closed: make(chan struct{})}
		c := &ownedTestBoard{closed: make(chan struct{})}
		ae, be, ce := ownedEntry(a), ownedEntry(b), ownedEntry(c)
		updates := NewScheduleUpdates()
		updates.SetInitial(ownedPlan(ae))
		updates.Submit(SchedulePlan{Rotation: ownedPlan(ae, be)}, nil)
		updates.Submit(SchedulePlan{Rotation: ownedPlan(be, ce)}, nil)
		synctest.Wait()
		assertClosed(t, a, false)
		assertClosed(t, b, false)
		assertClosed(t, c, false)
		change := updates.take(nil)
		updates.activate(change.plan.Rotation)
		synctest.Wait()
		assertClosed(t, a, true)
		assertClosed(t, b, false)
		assertClosed(t, c, false)
		updates.Close(context.Background())
		assertClosed(t, b, true)
		assertClosed(t, c, true)
		if a.closes.Load() != 1 || b.closes.Load() != 1 || c.closes.Load() != 1 {
			t.Fatal("cleanup was not called exactly once")
		}
	})
}

func TestRetirementWaitsForInFlightRender(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		old := &ownedTestBoard{started: make(chan struct{}), release: make(chan struct{}), closed: make(chan struct{})}
		next := &ownedTestBoard{closed: make(chan struct{})}
		initial := ownedPlan(ownedEntry(old))
		replacement := ownedPlan(ownedEntry(next))
		updates := NewScheduleUpdates()
		updates.SetInitial(initial)
		reload := &rotationReload{updates: updates, current: &initial}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			r := boardRotation{display: &fakeDisplay{}, reload: reload}
			r.run(ctx, initial.boards, nil, nil)
		}()
		<-old.started
		applied := make(chan struct{})
		updates.Submit(SchedulePlan{Rotation: replacement}, func() { close(applied) })
		synctest.Wait()
		assertClosed(t, old, false)
		select {
		case <-applied:
			t.Fatal("handoff applied during render")
		default:
		}
		close(old.release)
		<-applied
		synctest.Wait()
		assertClosed(t, old, true)
		assertClosed(t, next, false)
		cancel()
		<-done
		updates.Close(context.Background())
		assertClosed(t, next, true)
	})
}

func TestSupersededCandidateClosesWithoutDelayingSubmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		old := &ownedTestBoard{closed: make(chan struct{})}
		abandoned := &ownedTestBoard{closed: make(chan struct{})}
		next := &ownedTestBoard{closed: make(chan struct{})}
		a, b, c := ownedEntry(old), ownedEntry(abandoned), ownedEntry(next)
		updates := NewScheduleUpdates()
		updates.SetInitial(ownedPlan(a))
		updates.Submit(SchedulePlan{Rotation: ownedPlan(a, b)}, nil)
		updates.Submit(SchedulePlan{Rotation: ownedPlan(a, c)}, nil)
		synctest.Wait()
		assertClosed(t, old, false)
		assertClosed(t, abandoned, true)
		assertClosed(t, next, false)
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		updates.Close(ctx)
		assertClosed(t, old, true)
		assertClosed(t, next, true)
	})
}

func TestReloadCancelsCooperativeIndefiniteRender(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan struct{})
		observed := make(chan struct{})
		old := &cancellableStatic{render: func(ctx context.Context) (image.Image, error) {
			close(started)
			<-ctx.Done()
			close(observed)
			return nil, ctx.Err()
		}}
		oldEntry := makeEntry(old, 0)
		oldEntry.Instance = &plugins.BoardInstance{}
		next := ownedEntry(&ownedTestBoard{closed: make(chan struct{})})
		initial := ownedPlan(oldEntry)
		replacement := ownedPlan(next)
		updates := NewScheduleUpdates()
		updates.SetInitial(initial)
		reload := &rotationReload{updates: updates, current: &initial}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			r := boardRotation{display: &fakeDisplay{}, reload: reload}
			r.run(ctx, initial.boards, nil, nil)
		}()
		<-started
		applied := make(chan struct{})
		updates.Submit(SchedulePlan{Rotation: replacement}, func() { close(applied) })
		<-observed
		<-applied
		cancel()
		<-done
		updates.Close(context.Background())
	})
}

func TestReloadWaitsForFiniteVisit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		old := ownedEntry(&ownedTestBoard{closed: make(chan struct{})})
		duration := 3
		old.Config.DurationSeconds = &duration
		next := ownedEntry(&ownedTestBoard{closed: make(chan struct{})})
		initial := ownedPlan(old)
		updates := NewScheduleUpdates()
		updates.SetInitial(initial)
		reload := &rotationReload{updates: updates, current: &initial}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			r := boardRotation{display: &fakeDisplay{}, reload: reload}
			r.run(ctx, initial.boards, nil, nil)
		}()
		synctest.Wait()
		applied := make(chan struct{})
		updates.Submit(SchedulePlan{Rotation: ownedPlan(next)}, func() { close(applied) })
		time.Sleep(2 * time.Second)
		select {
		case <-applied:
			t.Fatal("finite visit was interrupted")
		default:
		}
		time.Sleep(time.Second)
		<-applied
		cancel()
		<-done
		updates.Close(context.Background())
	})
}

type blockedCleanupBoard struct {
	fakeStaticBoard
	entered, release, closed chan struct{}
	calls                    atomic.Int32
}

func (b *blockedCleanupBoard) Close() error {
	b.calls.Add(1)
	close(b.entered)
	<-b.release
	close(b.closed)
	return nil
}
func TestCleanupBudgetStopsWaitingWithoutRepeatingClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &blockedCleanupBoard{entered: make(chan struct{}), release: make(chan struct{}), closed: make(chan struct{})}
		entry := makeEntry(b, 1)
		entry.Instance = &plugins.BoardInstance{}
		updates := NewScheduleUpdates()
		updates.SetInitial(ownedPlan(entry))
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		updates.Close(ctx)
		if ctx.Err() != context.DeadlineExceeded || b.calls.Load() != 1 {
			t.Fatal("cleanup did not respect its wait budget")
		}
		close(b.release)
		updates.Close(context.Background())
		if b.calls.Load() != 1 {
			t.Fatal("cleanup invoked twice")
		}
	})
}
