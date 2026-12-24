package plugins

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	library "github.com/benwiebe/udb-plugin-library"
	"github.com/benwiebe/udb-plugin-library/types"
)

type datasourceEvent struct {
	id          string
	initialized bool
	result      datasourceStartupResult
}

// DatasourceCoordinator starts instances independently and owns their cleanup.
// Its prepare hook can wire alert publishers and power hints after Init and before
// Start. Events are serialized for the caller so startup reporting is safe.
type DatasourceCoordinator struct {
	ctx       context.Context
	cancel    context.CancelFunc
	instances map[string]*datasourceLifecycle
	events    chan datasourceEvent
	recovered chan string
	report    StartupErrorReporter
	done      StartupItemDone
	status    *RuntimeStatus
	progress  func(string, types.Datasource)
}

func BeginDatasources(parent context.Context, selected PluginData, configs config.DatasourcesConfig, globalDeadline time.Time, timeout time.Duration, prepare func(context.Context, context.Context, string, types.Datasource) (func(), error), report StartupErrorReporter, done StartupItemDone, statuses ...*RuntimeStatus) *DatasourceCoordinator {
	ctx, cancel := context.WithCancel(context.WithoutCancel(parent))
	c := &DatasourceCoordinator{ctx: ctx, cancel: cancel, instances: make(map[string]*datasourceLifecycle), events: make(chan datasourceEvent, 3*len(configs)), recovered: make(chan string, len(configs)), report: report, done: done}
	if len(statuses) > 0 {
		c.status = statuses[0]
	}
	idCounts := make(map[string]int, len(configs))
	for _, cfg := range configs {
		idCounts[cfg.Id]++
	}
	for _, cfg := range configs {
		if cfg.Id == "" || idCounts[cfg.Id] != 1 {
			slog.Error("datasource ID is empty or duplicated", "datasource", cfg.Id)
			c.status.source(cfg.Id, "unavailable", "Datasource ID is empty or duplicated.")
			report.notify()
			done.report()
			continue
		}
		instanceTimeout, err := cfg.StartupTimeout(timeout)
		if err != nil {
			slog.Error("invalid datasource startup timeout", "datasource", cfg.Id, "err", err)
			c.status.source(cfg.Id, "unavailable", "Invalid datasource startup timeout.")
			report.notify()
			done.report()
			continue
		}
		plugin, ok := selected.ById[cfg.Plugin].(library.UdbDatasourcePlugin)
		if !ok {
			slog.Error("datasource plugin unavailable", "plugin", cfg.Plugin, "datasource", cfg.Id)
			c.status.source(cfg.Id, "unavailable", "Datasource plugin is unavailable.")
			report.notify()
			done.report()
			continue
		}
		factory := plugin.GetDatasourceMap()[cfg.DatasourceId]
		if factory == nil {
			slog.Error("datasource factory unavailable", "datasource", cfg.Id)
			c.status.source(cfg.Id, "unavailable", "Datasource type is unavailable.")
			report.notify()
			done.report()
			continue
		}
		source := factory()
		if nilInstance(source) {
			slog.Error("factory returned no datasource", "datasource", cfg.Id)
			c.status.source(cfg.Id, "unavailable", "Datasource factory returned no instance.")
			report.notify()
			done.report()
			continue
		}
		id := cfg.Id
		deadline := time.Now().Add(instanceTimeout)
		if globalDeadline.Before(deadline) {
			deadline = globalDeadline
		}
		instance := beginDatasourceWithStartup(parent, ctx, source, cfg.Config, deadline, func(ctx, lifetime context.Context, ds types.Datasource) (func(), error) {
			var stop func()
			var err error
			if prepare != nil {
				stop, err = prepare(ctx, lifetime, id, ds)
			}
			if err == nil {
				select {
				case c.events <- datasourceEvent{id: id, initialized: true}:
				case <-ctx.Done():
				}
			}
			return stop, err
		})
		c.instances[id] = instance
		go func() {
			for result := range instance.results {
				select {
				case c.events <- datasourceEvent{id: id, result: result}:
				case <-ctx.Done():
					return
				}
			}
		}()
	}
	return c
}

// SetProgress registers startup notifications before WaitRequired begins.
func (c *DatasourceCoordinator) SetProgress(progress func(string, types.Datasource)) {
	c.progress = progress
}

// WaitInitial waits for every source's initial readiness outcome.
func (c *DatasourceCoordinator) WaitInitial() map[string]types.Datasource {
	return c.WaitRequired(func(string) bool { return true })
}

// WaitRequired does not wait for sources which the callback identifies as
// unrelated. The callback is rechecked after each successful initialization,
// when the source's type catalog is available.
func (c *DatasourceCoordinator) WaitRequired(required func(string) bool) map[string]types.Datasource {
	ready := make(map[string]types.Datasource)
	awaiting := make(map[string]bool, len(c.instances))
	monitor := make(map[string]bool)
	initialOutcome := make(map[string]bool)
	for id := range c.instances {
		if required(id) {
			awaiting[id] = true
		} else {
			monitor[id] = true
		}
	}
	handle := func(event datasourceEvent) {
		if event.initialized {
			if c.progress != nil {
				c.progress(event.id, nil)
			}
			if awaiting[event.id] && !required(event.id) {
				delete(awaiting, event.id)
				monitor[event.id] = true
			}
			return
		}
		if !initialOutcome[event.id] {
			initialOutcome[event.id] = true
			wasAwaited := awaiting[event.id]
			delete(awaiting, event.id)
			if event.result.ready {
				if c.progress != nil {
					c.progress(event.id, c.instances[event.id].source)
				}
				c.status.source(event.id, "ready", "")
				if wasAwaited {
					ready[event.id] = c.instances[event.id].source
				} else {
					c.recovered <- event.id
				}
				delete(monitor, event.id)
			} else {
				reason := "Datasource startup failed; check the UDB log."
				state := "unavailable"
				if event.result.timeout {
					state = "timed out"
					reason = "Datasource initialization or start exceeded the startup timeout."
					if event.result.recoverable {
						reason = "Initial readiness exceeded the startup timeout."
					}
				} else if event.result.err != nil && strings.HasPrefix(event.result.err.Error(), "initialize datasource:") {
					reason = "Datasource initialization failed; check the UDB log."
				} else if event.result.err != nil && strings.HasPrefix(event.result.err.Error(), "start datasource:") {
					reason = "Datasource start failed; check the UDB log."
				}
				c.status.source(event.id, state, reason)
				slog.Error("datasource startup failed", "datasource", event.id, "err", event.result.err)
				c.report.notify()
				if event.result.recoverable {
					monitor[event.id] = true
				} else {
					delete(monitor, event.id)
				}
			}
			c.done.report()
			return
		}
		if monitor[event.id] && event.result.ready {
			if c.progress != nil {
				c.progress(event.id, c.instances[event.id].source)
			}
			c.status.source(event.id, "ready", "")
			slog.Info("datasource recovered", "datasource", event.id)
			delete(monitor, event.id)
			c.recovered <- event.id
		}
	}
	for len(awaiting) > 0 {
		select {
		case <-c.ctx.Done():
			return ready
		case event := <-c.events:
			handle(event)
		}
	}
	go func() {
		defer close(c.recovered)
		for len(monitor) > 0 {
			select {
			case <-c.ctx.Done():
				return
			case event := <-c.events:
				handle(event)
			}
		}
	}()
	return ready
}

func (c *DatasourceCoordinator) Stop(ctx context.Context) {
	c.cancel()
	for id, instance := range c.instances {
		if err := instance.stop(ctx); err != nil {
			slog.Error("datasource cleanup incomplete", "datasource", id, "err", err)
		}
	}
}

// Recoveries reports source IDs that become ready after their startup timeout.
func (c *DatasourceCoordinator) Recoveries() <-chan string { return c.recovered }

// Source returns the instance for a configured ID.
func (c *DatasourceCoordinator) Source(id string) types.Datasource {
	if instance := c.instances[id]; instance != nil {
		return instance.source
	}
	return nil
}
