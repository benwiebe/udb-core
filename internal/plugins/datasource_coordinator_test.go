package plugins

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-plugin-library/types"
)

func TestDatasourceCoordinatorContinuesAndReportsRecovery(t *testing.T) {
	ready := make(chan struct{})
	close(ready)
	late := make(chan struct{})
	first := &lifecycleSource{ready: ready, stopped: make(chan struct{})}
	second := &lifecycleSource{ready: late, stopped: make(chan struct{})}
	plugin := &fakeDatasourcePlugin{ds: map[string]types.DatasourceFactory{
		"ready": func() types.Datasource { return first },
		"late":  func() types.Datasource { return second },
	}}
	completed, warnings := 0, 0
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := BeginDatasources(ctx, PluginData{ById: PluginMap{"test": plugin}}, config.DatasourcesConfig{
		{Id: "one", Plugin: "test", DatasourceId: "ready"},
		{Id: "two", Plugin: "test", DatasourceId: "late"},
	}, time.Now().Add(time.Second), 20*time.Millisecond, nil, func() { warnings++ }, func() { completed++ })
	initial := c.WaitInitial()
	if len(initial) != 1 || initial["one"] != first || warnings != 1 || completed != 2 {
		t.Fatalf("initial %v, warnings %d, completed %d", initial, warnings, completed)
	}
	close(late)
	select {
	case id := <-c.recovered:
		if id != "two" {
			t.Fatalf("recovered %q", id)
		}
	case <-time.After(time.Second):
		t.Fatal("no recovery event")
	}
	budget, end := context.WithTimeout(context.Background(), time.Second)
	defer end()
	c.Stop(budget)
	if first.stopCount.Load() != 1 || second.stopCount.Load() != 1 {
		t.Fatal("not all initialized instances were stopped exactly once")
	}
}

func TestDatasourceCoordinatorKeepsRecoveryWhileWaitingForOtherSources(t *testing.T) {
	readyA, readyB := make(chan struct{}), make(chan struct{})
	a := &lifecycleSource{ready: readyA, stopped: make(chan struct{})}
	bStarted := make(chan struct{})
	b := &lifecycleSource{ready: readyB, stopped: make(chan struct{}), init: func(context.Context) error { <-bStarted; return nil }}
	plugin := &fakeDatasourcePlugin{ds: map[string]types.DatasourceFactory{
		"a": func() types.Datasource { return a }, "b": func() types.Datasource { time.Sleep(40 * time.Millisecond); return b },
	}}
	firstTimeout := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := BeginDatasources(ctx, PluginData{ById: PluginMap{"test": plugin}}, config.DatasourcesConfig{
		{Id: "a", Plugin: "test", DatasourceId: "a"}, {Id: "b", Plugin: "test", DatasourceId: "b"},
	}, time.Now().Add(time.Second), 100*time.Millisecond, nil, func() {
		select {
		case firstTimeout <- struct{}{}:
		default:
		}
	}, nil)
	initial := make(chan map[string]types.Datasource, 1)
	go func() { initial <- c.WaitInitial() }()
	select {
	case <-firstTimeout:
	case <-time.After(time.Second):
		t.Fatal("no timeout")
	}
	close(readyA)
	close(bStarted)
	close(readyB)
	<-initial
	select {
	case id := <-c.Recoveries():
		if id != "a" {
			t.Fatalf("recovered %q", id)
		}
	case <-time.After(time.Second):
		t.Fatal("recovery was lost")
	}
	budget, end := context.WithTimeout(context.Background(), time.Second)
	defer end()
	c.Stop(budget)
}

func TestGlobalDeadlineCapsDatasourceOverride(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := &lifecycleSource{ready: make(chan struct{}), stopped: make(chan struct{})}
		plugin := &fakeDatasourcePlugin{ds: map[string]types.DatasourceFactory{"source": func() types.Datasource { return source }}}
		override := 30
		c := BeginDatasources(context.Background(), PluginData{ById: PluginMap{"test": plugin}}, config.DatasourcesConfig{
			{Id: "one", Plugin: "test", DatasourceId: "source", StartupTimeoutSeconds: &override},
		}, time.Now().Add(5*time.Second), 10*time.Second, nil, nil, nil)
		finished := make(chan map[string]types.Datasource, 1)
		go func() { finished <- c.WaitInitial() }()
		synctest.Wait()
		time.Sleep(5 * time.Second)
		if ready := <-finished; len(ready) != 0 {
			t.Fatal("unready source was accepted")
		}
		c.Stop(context.Background())
	})
}

func TestUnusedDatasourceDoesNotHoldStartup(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	ready := make(chan struct{})
	source := &lifecycleSource{ready: ready, stopped: make(chan struct{}), init: func(context.Context) error { close(entered); <-release; return nil }}
	plugin := &fakeDatasourcePlugin{ds: map[string]types.DatasourceFactory{"source": func() types.Datasource { return source }}}
	c := BeginDatasources(context.Background(), PluginData{ById: PluginMap{"test": plugin}}, config.DatasourcesConfig{{Id: "unused", Plugin: "test", DatasourceId: "source"}}, time.Now().Add(time.Second), time.Second, nil, nil, nil)
	<-entered
	finished := make(chan map[string]types.Datasource, 1)
	go func() { finished <- c.WaitRequired(func(string) bool { return false }) }()
	select {
	case result := <-finished:
		if len(result) != 0 {
			t.Fatal("unready source was accepted")
		}
	case <-time.After(time.Second):
		t.Fatal("unused source held startup")
	}
	close(release)
	close(ready)
	select {
	case id := <-c.Recoveries():
		if id != "unused" {
			t.Fatalf("got %q", id)
		}
	case <-time.After(time.Second):
		t.Fatal("unused source readiness was not reported")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	c.Stop(ctx)
}

func TestDatasourceLifetimeOutlivesStartupCancellationUntilConsumersStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ready := make(chan struct{})
		close(ready)
		source := &lifecycleSource{ready: ready, stopped: make(chan struct{})}
		plugin := &fakeDatasourcePlugin{ds: map[string]types.DatasourceFactory{"source": func() types.Datasource { return source }}}
		startup, cancel := context.WithCancel(context.Background())
		c := BeginDatasources(startup, PluginData{ById: PluginMap{"test": plugin}}, config.DatasourcesConfig{{Id: "source", Plugin: "test", DatasourceId: "source"}}, time.Now().Add(time.Second), time.Second, nil, nil, nil)
		if len(c.WaitInitial()) != 1 {
			t.Fatal("source did not start")
		}
		cancel()
		synctest.Wait()
		select {
		case <-source.stopped:
			t.Fatal("source stopped before its consumers were stopped")
		default:
		}
		ctx, end := context.WithTimeout(context.Background(), time.Second)
		defer end()
		c.Stop(ctx)
		if source.stopCount.Load() != 1 {
			t.Fatal("source was not stopped exactly once")
		}
	})
}

func TestDatasourceCoordinatorReportsFactoryInitAndStartOutcomes(t *testing.T) {
	ready := make(chan struct{})
	close(ready)
	successful := &lifecycleSource{ready: ready, stopped: make(chan struct{})}
	initFailed := &lifecycleSource{ready: ready, stopped: make(chan struct{}), init: func(context.Context) error { return errors.New("bad config") }}
	startFailed := &lifecycleSource{ready: ready, stopped: make(chan struct{}), start: func(context.Context) error { return errors.New("offline") }}
	plugin := &fakeDatasourcePlugin{ds: map[string]types.DatasourceFactory{
		"good":      func() types.Datasource { return successful },
		"bad-init":  func() types.Datasource { return initFailed },
		"bad-start": func() types.Datasource { return startFailed },
		"nil":       func() types.Datasource { return nil },
	}}
	warnings, completed := 0, 0
	c := BeginDatasources(context.Background(), PluginData{ById: PluginMap{"test": plugin}}, config.DatasourcesConfig{
		{Id: "good", Plugin: "test", DatasourceId: "good"},
		{Id: "bad-init", Plugin: "test", DatasourceId: "bad-init"},
		{Id: "bad-start", Plugin: "test", DatasourceId: "bad-start"},
		{Id: "nil", Plugin: "test", DatasourceId: "nil"},
	}, time.Now().Add(time.Second), time.Second, nil, func() { warnings++ }, func() { completed++ })
	got := c.WaitInitial()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	c.Stop(ctx)
	if len(got) != 1 || got["good"] != successful || warnings != 3 || completed != 4 {
		t.Fatalf("got %v, warnings %d, completed %d", got, warnings, completed)
	}
	if successful.stopCount.Load() != 1 || initFailed.stopCount.Load() != 0 || startFailed.stopCount.Load() != 1 {
		t.Fatal("cleanup ownership was incorrect")
	}
}

func TestDatasourceCoordinatorStartsInstancesConcurrently(t *testing.T) {
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	ready := make(chan struct{})
	close(ready)
	makeSource := func() *lifecycleSource {
		return &lifecycleSource{ready: ready, stopped: make(chan struct{}), start: func(ctx context.Context) error {
			entered <- struct{}{}
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}}
	}
	first, second := makeSource(), makeSource()
	plugin := &fakeDatasourcePlugin{ds: map[string]types.DatasourceFactory{"one": func() types.Datasource { return first }, "two": func() types.Datasource { return second }}}
	c := BeginDatasources(context.Background(), PluginData{ById: PluginMap{"test": plugin}}, config.DatasourcesConfig{{Id: "one", Plugin: "test", DatasourceId: "one"}, {Id: "two", Plugin: "test", DatasourceId: "two"}}, time.Now().Add(time.Second), time.Second, nil, nil, nil)
	for range 2 {
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("sources did not start concurrently")
		}
	}
	close(release)
	if len(c.WaitInitial()) != 2 {
		t.Fatal("sources did not become ready")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	c.Stop(ctx)
}

func TestDatasourceCoordinatorInitializesConcurrentlyAndPassesConfig(t *testing.T) {
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	first := &synchronizedInitDatasource{entered: entered, release: release}
	second := &synchronizedInitDatasource{entered: entered, release: release}
	plugin := &fakeDatasourcePlugin{ds: map[string]types.DatasourceFactory{"one": func() types.Datasource { return first }, "two": func() types.Datasource { return second }}}
	c := BeginDatasources(context.Background(), PluginData{ById: PluginMap{"test": plugin}}, config.DatasourcesConfig{{Id: "one", Plugin: "test", DatasourceId: "one"}, {Id: "two", Plugin: "test", DatasourceId: "two"}}, time.Now().Add(time.Second), time.Second, nil, nil, nil)
	for range 2 {
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("sources did not initialize concurrently")
		}
	}
	close(release)
	if len(c.WaitInitial()) != 2 {
		t.Fatal("sources did not become ready")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	c.Stop(ctx)
}

func TestDatasourceCoordinatorPassesInstanceConfig(t *testing.T) {
	source := &fakeDatasource{}
	plugin := &fakeDatasourcePlugin{ds: map[string]types.DatasourceFactory{"source": func() types.Datasource { return source }}}
	c := BeginDatasources(context.Background(), PluginData{ById: PluginMap{"test": plugin}}, config.DatasourcesConfig{{Id: "one", Plugin: "test", DatasourceId: "source", Config: []byte(`{"value":12}`)}}, time.Now().Add(time.Second), time.Second, nil, nil, nil)
	if len(c.WaitInitial()) != 1 || !source.initCalled || string(source.initConfig) != `{"value":12}` || !source.started {
		t.Fatal("source did not receive its configuration or start")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	c.Stop(ctx)
}

func TestCoordinatorStopsInstancesConcurrentlyWithSharedBudget(t *testing.T) {
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	first := &waitingStopDatasource{entered: entered, release: release}
	second := &waitingStopDatasource{entered: entered, release: release}
	plugin := &fakeDatasourcePlugin{ds: map[string]types.DatasourceFactory{"one": func() types.Datasource { return first }, "two": func() types.Datasource { return second }}}
	c := BeginDatasources(context.Background(), PluginData{ById: PluginMap{"test": plugin}}, config.DatasourcesConfig{{Id: "one", Plugin: "test", DatasourceId: "one"}, {Id: "two", Plugin: "test", DatasourceId: "two"}}, time.Now().Add(time.Second), time.Second, nil, nil, nil)
	if len(c.WaitInitial()) != 2 {
		t.Fatal("sources did not start")
	}
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan struct{})
	go func() { c.Stop(ctx); close(finished) }()
	for range 2 {
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("cleanup did not run concurrently")
		}
	}
	cancel()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("shared cleanup budget was ignored")
	}
	close(release)
}

func TestCoordinatorRejectsAllDuplicateDatasourceIDs(t *testing.T) {
	calls := 0
	plugin := &fakeDatasourcePlugin{ds: map[string]types.DatasourceFactory{"source": func() types.Datasource { calls++; return &fakeDatasource{} }}}
	warnings, completed := 0, 0
	c := BeginDatasources(context.Background(), PluginData{ById: PluginMap{"test": plugin}}, config.DatasourcesConfig{{Id: "same", Plugin: "test", DatasourceId: "source"}, {Id: "same", Plugin: "test", DatasourceId: "source"}}, time.Now().Add(time.Second), time.Second, nil, func() { warnings++ }, func() { completed++ })
	if len(c.WaitInitial()) != 0 || calls != 0 || warnings != 2 || completed != 2 {
		t.Fatalf("calls %d, warnings %d, completed %d", calls, warnings, completed)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	c.Stop(ctx)
}

func TestDatasourceCoordinatorRejectsTypedNilFactoryResult(t *testing.T) {
	var missing *fakeDatasource
	plugin := &fakeDatasourcePlugin{ds: map[string]types.DatasourceFactory{"source": func() types.Datasource { return missing }}}
	warnings, completed := 0, 0
	c := BeginDatasources(context.Background(), PluginData{ById: PluginMap{"test": plugin}}, config.DatasourcesConfig{{Id: "source", Plugin: "test", DatasourceId: "source"}}, time.Now().Add(time.Second), time.Second, nil, func() { warnings++ }, func() { completed++ })
	if len(c.WaitInitial()) != 0 || warnings != 1 || completed != 1 {
		t.Fatalf("warnings %d, completed %d", warnings, completed)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	c.Stop(ctx)
}
