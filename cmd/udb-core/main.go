package main

import (
	"context"
	"errors"
	"image"
	"log/slog"
	"maps"
	"net"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/display"
	"github.com/benwiebe/udb-core/internal/display/host"
	"github.com/benwiebe/udb-core/internal/management"
	"github.com/benwiebe/udb-core/internal/plugins"
	"github.com/benwiebe/udb-core/internal/scheduler"
	udblibrary "github.com/benwiebe/udb-plugin-library"
	"github.com/benwiebe/udb-plugin-library/types"
)

func main() {
	os.Exit(run())
}

func run() int {
	slog.Info("starting Universal Display Board")
	if os.Geteuid() == 0 {
		slog.Error("Core must run unprivileged; launch the built udb command with a non-root runtime account")
		return 1
	}
	var socket net.Conn
	if len(os.Args) == 2 && os.Args[1] == host.CoreArgument {
		var err error
		socket, err = host.InheritedSocket()
		if err != nil {
			slog.Error("failed to connect to display host", "err", err)
			return 1
		}
		defer socket.Close()
	}

	configStarted := time.Now()
	configLoader := config.NewDefaultConfigLoader()
	if err := configLoader.Load(); err != nil {
		slog.Error("failed to load config", "err", err)
		return 1
	}
	appConfig := configLoader.GetConfig()
	powerSchedule, err := scheduler.NewPowerSchedule(appConfig.Scheduling, appConfig.PowerManagement, appConfig.Display.Brightness)
	if err != nil {
		slog.Error("invalid schedule", "err", err)
		return 1
	}
	power := scheduler.NewPowerController(powerSchedule)
	slog.Info("config loaded", "elapsed", time.Since(configStarted))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigChan
		slog.Info("shutting down")
		cancel()
	}()

	var displayFailed atomic.Bool
	var reportFailure sync.Once
	displayStarted := time.Now()
	displayInstance, closeDisplay, err := display.OpenSession(ctx, appConfig.Display, socket, func(err error) {
		reportFailure.Do(func() {
			slog.Error("display host connection failed", "err", err)
			displayFailed.Store(true)
			cancel()
		})
	})
	if err != nil {
		slog.Error("failed to initialize display", "err", err)
		return 1
	}
	defer closeDisplay()
	slog.Info("display ready", "elapsed", time.Since(displayStarted))
	var background sync.WaitGroup
	var configEditor atomic.Pointer[config.ScheduleEditor]
	var playback *scheduler.PlaybackController
	runtimeStatus := plugins.NewRuntimeStatus(appConfig)
	var stopDatasources func(context.Context)
	var plans *scheduler.ScheduleUpdates
	defer func() {
		cancel()
		background.Wait()
		budget, cancelBoards := context.WithTimeout(context.Background(), 10*time.Second)
		if plans != nil {
			plans.Close(budget)
		}
		if stopDatasources != nil {
			stopDatasources(budget)
		}
		cancelBoards()
	}()
	if appConfig.Management.IsEnabled() {
		playback = scheduler.NewPlaybackController()
		background.Go(func() {
			stop, err := management.Start(ctx, appConfig.Management, power, playback, configEditor.Load, runtimeStatus.Snapshot)
			if err != nil {
				if ctx.Err() == nil {
					slog.Error("failed to start management server", "err", err)
				}
				return
			}
			<-ctx.Done()
			stop()
		})
	}

	selected, total := plugins.StartupItems(udblibrary.Registered(), appConfig)
	var completed atomic.Int64
	updates := make(chan struct{}, 1)
	done := func() {
		completed.Add(1)
		// A slow display can skip intermediate counts and draw the latest one.
		select {
		case updates <- struct{}{}:
		default:
		}
	}
	splash := func(warning, hadError bool) image.Image {
		return display.StartupProgressSplash(appConfig.Display.Width, appConfig.Display.Height, int(completed.Load()), total, warning, hadError)
	}
	plans = scheduler.NewScheduleUpdates()
	err = scheduler.RunWithSplash(ctx, displayInstance, power, splash, updates, plans, func(report plugins.StartupErrorReporter) (scheduler.StartupRotation, error) {
		rotation, runtime, err := initializeRotation(ctx, appConfig, selected, power, report, done, runtimeStatus)
		if runtime != nil {
			stopDatasources = runtime.cleanup
			plans.SetInitial(rotation.Plan)
		}
		rotation.Playback = playback
		if err == nil && (rotation.AllowEmpty || len(rotation.Boards) != 0 || rotation.Alerts.HasRoutes()) {
			editor := newScheduleEditor(configLoader, runtime, plans, rotation.Plan, appConfig.Display.Brightness)
			configEditor.Store(editor)
			background.Go(func() { editor.Watch(ctx) })
			if runtime.sources != nil {
				background.Go(func() {
					for {
						select {
						case id, ok := <-runtime.sources.Recoveries():
							if !ok {
								return
							}
							if err := runtime.recover(id); err != nil {
								slog.Error("datasource recovery could not be applied", "datasource", id, "err", err)
							}
						case <-ctx.Done():
							return
						}
					}
				})
			}
		}
		return rotation, err
	})
	if err != nil || displayFailed.Load() {
		return 1
	}
	return 0
}

type rotationConfig struct {
	runtime  *plugins.BoardRuntime
	compiler *scheduler.ScheduleCompiler
	snapshot plugins.BoardSnapshot
	cleanup  func(context.Context)
	status   *plugins.RuntimeStatus
	sources  *plugins.DatasourceCoordinator
	catalog  map[string]plugins.DatasourceDescriptor
	ready    map[string]types.Datasource
	recover  func(string) error
}

func playlistBoardOptions(entries []plugins.BoardEntry) []config.PlaylistBoardOption {
	boards := make([]config.PlaylistBoardOption, 0, len(entries))
	for _, board := range entries {
		if board.Config.ID != "" {
			boards = append(boards, config.PlaylistBoardOption{ID: board.Config.ID, Name: board.Name, DurationSeconds: board.Config.EffectiveDurationSeconds()})
		}
	}
	return boards
}

func newScheduleEditor(loader *config.ConfigLoader, runtime *rotationConfig, plans *scheduler.ScheduleUpdates, initial scheduler.RotationPlan, defaultBrightness int) *config.ScheduleEditor {
	boardRuntime, compiler := runtime.runtime, runtime.compiler
	rotation := initial
	snapshot := runtime.snapshot
	currentConfig := loader.GetConfig()
	options := playlistBoardOptions(snapshot.Boards())
	var catalog config.BoardCatalog
	if loader.GetConfig().Management.IsEnabled() {
		catalog = boardRuntime.Catalog(snapshot)
	}
	editor := config.NewScheduleEditorWithContext(loader, catalog, options, func(prepareCtx context.Context, cfg *config.RootConfig) (config.PreparedConfig, error) {
		power, err := scheduler.NewPowerSchedule(cfg.Scheduling, cfg.PowerManagement, defaultBrightness)
		if err != nil {
			return config.PreparedConfig{}, err
		}
		previousSnapshot := snapshot
		nextSnapshot, nextRotation, nextOptions := snapshot, rotation, options
		sameBoards := snapshot.Matches(cfg)
		if !sameBoards {
			nextSnapshot, err = boardRuntime.PrepareContext(prepareCtx, snapshot, cfg)
			if err != nil {
				return config.PreparedConfig{}, err
			}
		}
		if !sameBoards || !rotation.Matches(cfg.Scheduling) {
			boards, alerts := nextSnapshot.Boards(), nextSnapshot.AlertBoards()
			if len(boards) == 0 && len(alerts) == 0 && (len(cfg.Boards) != 0 || len(cfg.AlertBoards) != 0) {
				if !sameBoards {
					boardRuntime.Discard(previousSnapshot, nextSnapshot)
				}
				return config.PreparedConfig{}, errors.New("no configured boards are available to display")
			}
			nextRotation, err = compiler.CompileRotation(cfg.Scheduling, cfg.Boards, boards, alerts, true)
			if err != nil {
				if !sameBoards {
					boardRuntime.Discard(previousSnapshot, nextSnapshot)
				}
				return config.PreparedConfig{}, err
			}
			if !sameBoards {
				nextOptions = playlistBoardOptions(boards)
			}
		}
		return config.PreparedConfig{
			Boards: nextOptions,
			Discard: func() {
				if !sameBoards {
					boardRuntime.Discard(previousSnapshot, nextSnapshot)
				}
			},
			Submit: func(applied func()) {
				snapshot, rotation, options = nextSnapshot, nextRotation, nextOptions
				currentConfig = cfg
				plans.Submit(scheduler.SchedulePlan{Rotation: rotation, Power: power}, func() { runtime.status.SetBoards(nextSnapshot); applied() })
			},
		}, nil
	})
	if runtime.sources != nil {
		runtime.recover = func(id string) error {
			return editor.Reconcile(func() (config.PreparedConfig, error) {
				source := runtime.sources.Source(id)
				if source == nil {
					return config.PreparedConfig{}, errors.New("recovered datasource is unavailable")
				}
				runtime.ready[id] = source
				runtime.catalog[id] = plugins.DescribeDatasource(source)
				boardRuntime.AddReadySource(id, source)
				boardRuntime.SetConfiguredSources(currentConfig.Datasources)
				previousSnapshot := snapshot
				nextSnapshot := boardRuntime.Recover(snapshot, id)
				boards, alerts := nextSnapshot.Boards(), nextSnapshot.AlertBoards()
				nextCompiler := scheduler.NewRuntimeScheduleCompilerWithCatalog(currentConfig.Datasources, runtime.catalog, runtime.ready)
				nextRotation, err := nextCompiler.CompileRotation(currentConfig.Scheduling, currentConfig.Boards, boards, alerts, false)
				if err != nil {
					boardRuntime.Discard(previousSnapshot, nextSnapshot)
					return config.PreparedConfig{}, err
				}
				power, err := scheduler.NewPowerSchedule(currentConfig.Scheduling, currentConfig.PowerManagement, defaultBrightness)
				if err != nil {
					boardRuntime.Discard(previousSnapshot, nextSnapshot)
					return config.PreparedConfig{}, err
				}
				nextOptions := playlistBoardOptions(boards)
				return config.PreparedConfig{Boards: nextOptions, Submit: func(applied func()) {
					snapshot, rotation, options, compiler = nextSnapshot, nextRotation, nextOptions, nextCompiler
					plans.Submit(scheduler.SchedulePlan{Rotation: rotation, Power: power}, func() { runtime.status.SetBoards(nextSnapshot); applied() })
				}}, nil
			})
		}
	}
	return editor
}

func initializeRotation(ctx context.Context, appConfig *config.RootConfig, selected plugins.PluginList, power *scheduler.PowerController, report plugins.StartupErrorReporter, done plugins.StartupItemDone, statuses ...*plugins.RuntimeStatus) (scheduler.StartupRotation, *rotationConfig, error) {
	var status *plugins.RuntimeStatus
	if len(statuses) > 0 {
		status = statuses[0]
	}
	originalReport, originalDone := report, done
	var progressMu sync.Mutex
	report = func() {
		progressMu.Lock()
		defer progressMu.Unlock()
		if originalReport != nil {
			originalReport()
		}
	}
	done = func() {
		progressMu.Lock()
		defer progressMu.Unlock()
		if originalDone != nil {
			originalDone()
		}
	}
	if err := appConfig.ValidateStartup(); err != nil {
		return scheduler.StartupRotation{}, nil, err
	}
	if err := appConfig.ValidateRendering(); err != nil {
		return scheduler.StartupRotation{}, nil, err
	}
	globalTimeout, datasourceTimeout, _ := appConfig.StartupDurations()
	startupDeadline := time.Now().Add(globalTimeout)
	startupCtx, cancelStartup := context.WithDeadline(ctx, startupDeadline)
	defer cancelStartup()
	pluginData := plugins.LoadPlugins(selected, appConfig.Plugins, report, done)
	slog.Info("plugins loaded")
	boards := plugins.LoadBoards(pluginData, appConfig.Boards, report, done)
	requiredIDs, automaticTypes := datasourceRequirements(appConfig, boards)

	dims := types.BoardDimensions{
		Width:  appConfig.Display.Width,
		Height: appConfig.Display.Height,
	}
	alertQueue := scheduler.NewAlertQueue(nil, nil)
	var catalogMu sync.Mutex
	catalog := make(map[string]plugins.DatasourceDescriptor)
	boardInitializations := &plugins.BoardInitializations{}
	sources := plugins.BeginDatasources(ctx, pluginData, appConfig.Datasources, startupDeadline, datasourceTimeout, func(startup, lifetime context.Context, id string, source types.Datasource) (func(), error) {
		if err := startup.Err(); err != nil {
			return nil, err
		}
		descriptor := plugins.DescribeDatasource(source)
		if err := startup.Err(); err != nil {
			return nil, err
		}
		catalogMu.Lock()
		catalog[id] = descriptor
		catalogMu.Unlock()
		alertQueue.RegisterDatasource(id, source)
		powerStopped := scheduler.StartDatasourcePower(lifetime, power, map[string]types.Datasource{id: source})
		return func() { <-powerStopped }, nil
	}, report, done, status)
	var cleanupOnce sync.Once
	cleanup := func(boardBudget context.Context) {
		cleanupOnce.Do(func() {
			boardInitializations.Wait(boardBudget)
			sourceBudget, cancelSources := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancelSources()
			sources.Stop(sourceBudget)
		})
	}
	success := false
	defer func() {
		if !success {
			budget, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cleanup(budget)
		}
	}()
	preparation := newStartupPreparation(startupCtx, boardInitializations, pluginData, appConfig, dims, boards, func() map[string]plugins.DatasourceDescriptor {
		catalogMu.Lock()
		defer catalogMu.Unlock()
		return maps.Clone(catalog)
	}, report, done)
	sources.SetProgress(preparation.progress)
	datasourceMap := sources.WaitRequired(func(id string) bool {
		if requiredIDs[id] {
			return true
		}
		if len(automaticTypes) == 0 {
			return false
		}
		catalogMu.Lock()
		descriptor, known := catalog[id]
		catalogMu.Unlock()
		return !known || automaticTypes[descriptor.Type]
	})
	initializedBoards, alertBoards := preparation.finish()
	if err := ctx.Err(); err != nil {
		preparation.discard(initializedBoards, alertBoards)
		return scheduler.StartupRotation{}, nil, err
	}
	catalogMu.Lock()
	catalogSnapshot := maps.Clone(catalog)
	catalogMu.Unlock()
	boardRuntime := plugins.NewBoardRuntimeWithCatalog(pluginData, catalogSnapshot, datasourceMap, dims)
	boardRuntime.SetContext(ctx)
	boardRuntime.SetInitializations(boardInitializations)
	boardRuntime.SetScalingPolicy(appConfig.ScalingPolicy())
	boardRuntime.SetConfiguredSources(appConfig.Datasources)
	alertQueue.SetStartupRoutes(alertBoards)
	slog.Info("datasources and boards prepared")
	compiler := scheduler.NewRuntimeScheduleCompilerWithCatalog(appConfig.Datasources, catalogSnapshot, datasourceMap)
	plan, err := compiler.CompileRotation(appConfig.Scheduling, appConfig.Boards, initializedBoards, alertBoards, false)
	if err != nil {
		boardRuntime.Discard(plugins.BoardSnapshot{}, plugins.NewBoardSnapshot(appConfig, initializedBoards, alertBoards))
		return scheduler.StartupRotation{}, nil, err
	}
	initialSnapshot := plugins.NewBoardSnapshot(appConfig, initializedBoards, alertBoards)
	status.SetBoards(initialSnapshot)
	degraded := len(initializedBoards) == 0 && (len(appConfig.Boards) != 0 || (len(alertBoards) == 0 && len(appConfig.AlertBoards) != 0))
	success = true
	return scheduler.StartupRotation{
		Boards:     initializedBoards,
		Plan:       plan,
		Alerts:     alertQueue,
		AllowEmpty: degraded || (len(appConfig.Boards) == 0 && len(appConfig.AlertBoards) == 0),
		Degraded:   degraded,
	}, &rotationConfig{
		runtime:  boardRuntime,
		compiler: compiler,
		snapshot: initialSnapshot,
		status:   status,
		cleanup:  cleanup,
		sources:  sources,
		catalog:  catalogSnapshot,
		ready:    datasourceMap,
	}, nil
}

// datasourceRequirements identifies sources needed for configured boards,
// alerts and scheduling conditions. Automatic bindings require checking each
// initialized source's type before deciding whether readiness is needed.
func datasourceRequirements(cfg *config.RootConfig, boards []plugins.BoardEntry) (map[string]bool, map[string]bool) {
	ids := make(map[string]bool)
	typesNeeded := make(map[string]bool)
	for _, board := range boards {
		required := board.DatasourceType()
		if required == "" {
			continue
		}
		if board.Config.Datasource != "" {
			ids[board.Config.Datasource] = true
		} else {
			typesNeeded[required] = true
		}
	}
	for _, alert := range cfg.AlertBoards {
		if alert.Datasource != "" {
			ids[alert.Datasource] = true
		}
	}
	var addCondition func(config.ConditionConfig)
	addCondition = func(condition config.ConditionConfig) {
		if condition.Datasource != "" {
			ids[condition.Datasource] = true
		}
		if condition.All != nil {
			for _, child := range *condition.All {
				addCondition(child)
			}
		}
		if condition.Any != nil {
			for _, child := range *condition.Any {
				addCondition(child)
			}
		}
	}
	for _, playlist := range cfg.Scheduling.Playlists {
		if playlist.When != nil {
			addCondition(*playlist.When)
		}
		for _, entry := range playlist.Boards {
			if entry.When != nil {
				addCondition(*entry.When)
			}
		}
	}
	for _, override := range cfg.Scheduling.BoardOverrides {
		addCondition(override.When)
	}
	return ids, typesNeeded
}
