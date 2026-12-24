package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/benwiebe/udb-plugin-library/types"
)

// datasourceStartupResult describes an initial outcome or a later recovery.
type datasourceStartupResult struct {
	ready       bool
	timeout     bool
	recoverable bool
	err         error
}

// datasourceLifecycle owns one initialized instance until Stop returns. Startup
// calls that ignore cancellation are allowed to finish, but are never overlapped
// with Stop and cannot revive an instance abandoned during Init or Start.
type datasourceLifecycle struct {
	source  types.Datasource
	cancel  context.CancelFunc
	results chan datasourceStartupResult
	done    chan struct{}
	stopErr error
}

// beginDatasource starts one instance with a deadline covering Init, Start and
// readiness. prepare runs after Init, before Start, to wire publishers and hints.
func beginDatasource(parent context.Context, source types.Datasource, raw json.RawMessage, deadline time.Time, prepare func(context.Context, context.Context, types.Datasource) (func(), error)) *datasourceLifecycle {
	return beginDatasourceWithStartup(parent, parent, source, raw, deadline, prepare)
}

func beginDatasourceWithStartup(startupParent, lifetimeParent context.Context, source types.Datasource, raw json.RawMessage, deadline time.Time, prepare func(context.Context, context.Context, types.Datasource) (func(), error)) *datasourceLifecycle {
	lifetime, cancel := context.WithCancel(lifetimeParent)
	instance := &datasourceLifecycle{source: source, cancel: cancel, results: make(chan datasourceStartupResult, 2), done: make(chan struct{})}
	go instance.run(startupParent, lifetime, raw, deadline, prepare)
	return instance
}

func (d *datasourceLifecycle) run(startupParent, lifetime context.Context, raw json.RawMessage, deadline time.Time, prepare func(context.Context, context.Context, types.Datasource) (func(), error)) {
	defer close(d.done)
	defer close(d.results)
	startup, cancelStartup := context.WithDeadline(startupParent, deadline)
	defer cancelStartup()
	stopCancellation := context.AfterFunc(lifetime, cancelStartup)
	defer stopCancellation()
	initResult := make(chan error, 1)
	go func() { initResult <- d.source.Init(startup, raw) }()
	var initialized bool
	var stopConsumers func()
	defer func() {
		d.cancel()
		if stopConsumers != nil {
			stopConsumers()
		}
		if initialized {
			d.stopErr = d.source.Stop()
		}
	}()
	select {
	case err := <-initResult:
		if err != nil {
			d.results <- datasourceStartupResult{err: fmt.Errorf("initialize datasource: %w", err)}
			return
		}
		initialized = true
		if startup.Err() != nil {
			d.results <- startupOutcome(startup.Err())
			return
		}
	case <-startup.Done():
		d.results <- startupOutcome(startup.Err())
		// Init owns cleanup on error; a successful late return transfers it.
		if err := <-initResult; err == nil {
			initialized = true
		}
		return
	}
	if prepare != nil {
		type prepareResult struct {
			stop func()
			err  error
		}
		prepared := make(chan prepareResult, 1)
		go func() {
			stop, err := prepare(startup, lifetime, d.source)
			prepared <- prepareResult{stop: stop, err: err}
		}()
		select {
		case result := <-prepared:
			stopConsumers = result.stop
			if result.err != nil {
				d.results <- datasourceStartupResult{err: result.err}
				return
			}
		case <-startup.Done():
			d.results <- startupOutcome(startup.Err())
			stopConsumers = (<-prepared).stop
			return
		}
	}
	if startup.Err() != nil {
		d.results <- startupOutcome(startup.Err())
		return
	}
	startResult := make(chan error, 1)
	go func() { startResult <- d.source.Start(lifetime) }()
	select {
	case err := <-startResult:
		if err != nil {
			d.results <- datasourceStartupResult{err: fmt.Errorf("start datasource: %w", err)}
			return
		}
		if startup.Err() != nil {
			d.results <- startupOutcome(startup.Err())
			return
		}
	case <-startup.Done():
		d.cancel()
		d.results <- startupOutcome(startup.Err())
		<-startResult
		return
	}
	ready := d.source.Ready()
	if ready == nil {
		d.results <- datasourceStartupResult{err: errors.New("datasource returned a nil readiness channel")}
		return
	}
	select {
	case <-ready:
		if startup.Err() != nil {
			outcome := startupOutcome(startup.Err())
			outcome.recoverable = outcome.timeout && lifetime.Err() == nil
			d.results <- outcome
			break
		}
		d.results <- datasourceStartupResult{ready: true}
		<-lifetime.Done()
		return
	case <-startup.Done():
		outcome := startupOutcome(startup.Err())
		outcome.recoverable = outcome.timeout && lifetime.Err() == nil
		d.results <- outcome
	}
	// Only a readiness timeout can recover; cancellation retires the instance.
	if !errors.Is(startup.Err(), context.DeadlineExceeded) || lifetime.Err() != nil {
		return
	}
	select {
	case <-ready:
		if lifetime.Err() == nil {
			d.results <- datasourceStartupResult{ready: true}
		}
		<-lifetime.Done()
	case <-lifetime.Done():
	}
}

func startupOutcome(err error) datasourceStartupResult {
	return datasourceStartupResult{timeout: errors.Is(err, context.DeadlineExceeded), err: err}
}

// stop cancels the instance and waits only as long as the caller's shared budget.
func (d *datasourceLifecycle) stop(ctx context.Context) error {
	d.cancel()
	select {
	case <-d.done:
		return d.stopErr
	case <-ctx.Done():
		return ctx.Err()
	}
}
