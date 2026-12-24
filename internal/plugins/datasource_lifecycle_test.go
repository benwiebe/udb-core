package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/benwiebe/udb-plugin-library/types"
)

type lifecycleSource struct {
	fakeDatasource
	init      func(context.Context) error
	start     func(context.Context) error
	ready     chan struct{}
	stopped   chan struct{}
	stopCount atomic.Int32
	stopErr   error
}

func (d *lifecycleSource) Init(ctx context.Context, _ json.RawMessage) error {
	if d.init != nil {
		return d.init(ctx)
	}
	return nil
}
func (d *lifecycleSource) Start(ctx context.Context) error {
	if d.start != nil {
		return d.start(ctx)
	}
	return nil
}
func (d *lifecycleSource) Ready() <-chan struct{} { return d.ready }
func (d *lifecycleSource) Stop() error            { d.stopCount.Add(1); close(d.stopped); return d.stopErr }

func receiveLifecycle(t *testing.T, d *datasourceLifecycle) datasourceStartupResult {
	t.Helper()
	select {
	case result := <-d.results:
		return result
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for lifecycle result")
		return datasourceStartupResult{}
	}
}

func TestDatasourceReadinessTimeoutCanRecover(t *testing.T) {
	d := &lifecycleSource{ready: make(chan struct{}), stopped: make(chan struct{})}
	instance := beginDatasource(context.Background(), d, nil, time.Now().Add(20*time.Millisecond), nil)
	initial := receiveLifecycle(t, instance)
	if !initial.timeout || initial.ready {
		t.Fatalf("unexpected initial result: %+v", initial)
	}
	select {
	case <-d.stopped:
		t.Fatal("readiness timeout stopped datasource")
	default:
	}
	close(d.ready)
	if recovered := receiveLifecycle(t, instance); !recovered.ready {
		t.Fatalf("unexpected recovery: %+v", recovered)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := instance.stop(ctx); err != nil {
		t.Fatal(err)
	}
	if d.stopCount.Load() != 1 {
		t.Fatalf("Stop called %d times", d.stopCount.Load())
	}
}

func TestDatasourceLateInitCleansUpAfterReturn(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	d := &lifecycleSource{ready: make(chan struct{}), stopped: make(chan struct{}), init: func(context.Context) error { close(entered); <-release; return nil }}
	instance := beginDatasource(context.Background(), d, nil, time.Now().Add(20*time.Millisecond), nil)
	<-entered
	if result := receiveLifecycle(t, instance); !result.timeout {
		t.Fatalf("expected timeout: %+v", result)
	}
	select {
	case <-d.stopped:
		t.Fatal("Stop overlapped Init")
	default:
	}
	close(release)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := instance.stop(ctx); err != nil {
		t.Fatal(err)
	}
	if d.stopCount.Load() != 1 {
		t.Fatalf("Stop called %d times", d.stopCount.Load())
	}
}

func TestDatasourceFailedInitOwnsCleanup(t *testing.T) {
	d := &lifecycleSource{ready: make(chan struct{}), stopped: make(chan struct{}), init: func(context.Context) error { return errors.New("bad config") }}
	instance := beginDatasource(context.Background(), d, nil, time.Now().Add(time.Second), nil)
	if result := receiveLifecycle(t, instance); result.err == nil {
		t.Fatal("missing initialization error")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := instance.stop(ctx); err != nil {
		t.Fatal(err)
	}
	if d.stopCount.Load() != 0 {
		t.Fatal("Stop called after failed Init")
	}
}

func TestDatasourceLateStartCannotRecoverAndStopsAfterReturn(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	d := &lifecycleSource{ready: make(chan struct{}), stopped: make(chan struct{}), start: func(context.Context) error { close(entered); <-release; return nil }}
	instance := beginDatasource(context.Background(), d, nil, time.Now().Add(20*time.Millisecond), nil)
	<-entered
	if result := receiveLifecycle(t, instance); !result.timeout {
		t.Fatalf("expected timeout: %+v", result)
	}
	close(d.ready)
	select {
	case <-d.stopped:
		t.Fatal("Stop overlapped Start")
	default:
	}
	close(release)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := instance.stop(ctx); err != nil {
		t.Fatal(err)
	}
	if d.stopCount.Load() != 1 {
		t.Fatalf("Stop called %d times", d.stopCount.Load())
	}
	if result, ok := <-instance.results; ok {
		t.Fatalf("abandoned Start recovered: %+v", result)
	}
}

func TestDatasourceStartFailureStillStops(t *testing.T) {
	d := &lifecycleSource{ready: make(chan struct{}), stopped: make(chan struct{}), start: func(context.Context) error { return errors.New("cannot start") }}
	instance := beginDatasource(context.Background(), d, nil, time.Now().Add(time.Second), nil)
	if result := receiveLifecycle(t, instance); result.err == nil {
		t.Fatal("missing startup error")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := instance.stop(ctx); err != nil {
		t.Fatal(err)
	}
	if d.stopCount.Load() != 1 {
		t.Fatalf("Stop called %d times", d.stopCount.Load())
	}
}

func TestDatasourceStopReportsCleanupFailure(t *testing.T) {
	failure := errors.New("cleanup failed")
	ready := make(chan struct{})
	close(ready)
	d := &lifecycleSource{ready: ready, stopped: make(chan struct{}), stopErr: failure}
	instance := beginDatasource(context.Background(), d, nil, time.Now().Add(time.Second), nil)
	if result := receiveLifecycle(t, instance); !result.ready {
		t.Fatalf("expected readiness: %+v", result)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := instance.stop(ctx); !errors.Is(err, failure) {
		t.Fatalf("stop returned %v, want cleanup failure", err)
	}
}

type waitingStopDatasource struct {
	fakeDatasource
	entered chan<- struct{}
	release <-chan struct{}
}

func (d *waitingStopDatasource) Stop() error { d.entered <- struct{}{}; <-d.release; return nil }

func TestDatasourceCancellationDuringInitWaitsForReturnBeforeStop(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	d := &lifecycleSource{ready: make(chan struct{}), stopped: make(chan struct{}), init: func(context.Context) error { close(entered); <-release; return nil }}
	parent, cancel := context.WithCancel(context.Background())
	instance := beginDatasource(parent, d, nil, time.Now().Add(time.Minute), nil)
	<-entered
	cancel()
	if result := receiveLifecycle(t, instance); !errors.Is(result.err, context.Canceled) {
		t.Fatalf("got %+v, want cancellation", result)
	}
	budget, end := context.WithCancel(context.Background())
	end()
	if err := instance.stop(budget); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want budget cancellation", err)
	}
	select {
	case <-d.stopped:
		t.Fatal("cleanup overlapped Init")
	default:
	}
	close(release)
	select {
	case <-d.stopped:
	case <-time.After(time.Second):
		t.Fatal("late cleanup did not run")
	}
}

func TestDatasourceNilReadinessIsFailure(t *testing.T) {
	d := &lifecycleSource{stopped: make(chan struct{})}
	instance := beginDatasource(context.Background(), d, nil, time.Now().Add(time.Second), nil)
	if result := receiveLifecycle(t, instance); result.err == nil {
		t.Fatal("nil readiness was accepted")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := instance.stop(ctx); err != nil {
		t.Fatal(err)
	}
	if d.stopCount.Load() != 1 {
		t.Fatalf("Stop called %d times", d.stopCount.Load())
	}
}

func TestDatasourceStopsConsumersBeforeSource(t *testing.T) {
	ready := make(chan struct{})
	close(ready)
	stoppedConsumer := make(chan struct{})
	release := make(chan struct{})
	d := &lifecycleSource{ready: ready, stopped: make(chan struct{})}
	instance := beginDatasource(context.Background(), d, nil, time.Now().Add(time.Second), func(_ context.Context, lifetime context.Context, _ types.Datasource) (func(), error) {
		go func() { <-lifetime.Done(); close(stoppedConsumer) }()
		return func() { <-stoppedConsumer; <-release }, nil
	})
	if result := receiveLifecycle(t, instance); !result.ready {
		t.Fatalf("expected ready: %+v", result)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	stopped := make(chan error, 1)
	go func() { stopped <- instance.stop(ctx) }()
	<-stoppedConsumer
	select {
	case <-d.stopped:
		t.Fatal("source stopped before consumer cleanup completed")
	default:
	}
	close(release)
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	if d.stopCount.Load() != 1 {
		t.Fatal("source was not stopped")
	}
}

func TestDatasourceStopsAfterPreparationIsCancelled(t *testing.T) {
	entered := make(chan struct{})
	prepareReturned := make(chan struct{})
	d := &lifecycleSource{ready: make(chan struct{}), stopped: make(chan struct{})}
	instance := beginDatasource(context.Background(), d, nil, time.Now().Add(time.Second), func(startup, _ context.Context, _ types.Datasource) (func(), error) {
		close(entered)
		<-startup.Done()
		close(prepareReturned)
		return nil, startup.Err()
	})
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := instance.stop(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-prepareReturned:
	default:
		t.Fatal("preparation did not return before cleanup")
	}
	if d.stopCount.Load() != 1 {
		t.Fatal("initialized source was not stopped")
	}
}
