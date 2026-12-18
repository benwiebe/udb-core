package main

import (
	"context"
	"image"
	"log/slog"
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
	var playlistEditor atomic.Pointer[config.ScheduleEditor]
	defer func() {
		cancel()
		background.Wait()
	}()
	if appConfig.Management.IsEnabled() {
		background.Go(func() {
			stop, err := management.Start(ctx, appConfig.Management.Listen, power, playlistEditor.Load)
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
	plans := scheduler.NewScheduleUpdates()
	err = scheduler.RunWithSplash(ctx, displayInstance, power, splash, updates, plans, func(report plugins.StartupErrorReporter) (scheduler.StartupRotation, error) {
		rotation, compiler, err := initializeRotation(ctx, appConfig, selected, power, report, done)
		if err == nil && (len(rotation.Boards) != 0 || rotation.Alerts != nil) {
			editor := newScheduleEditor(configLoader, compiler, plans, rotation, appConfig.Display.Brightness)
			playlistEditor.Store(editor)
			background.Go(func() { editor.Watch(ctx) })
		}
		return rotation, err
	})
	if err != nil || displayFailed.Load() {
		return 1
	}
	return 0
}

func newScheduleEditor(loader *config.ConfigLoader, compiler *scheduler.ScheduleCompiler, plans *scheduler.ScheduleUpdates, startup scheduler.StartupRotation, defaultBrightness int) *config.ScheduleEditor {
	boards := make([]config.PlaylistBoardOption, 0, len(startup.Boards))
	for _, board := range startup.Boards {
		if board.Config.ID != "" {
			boards = append(boards, config.PlaylistBoardOption{ID: board.Config.ID, Name: board.Board.GetName(), DurationSeconds: board.Config.DurationSeconds})
		}
	}
	initial := startup.Plan
	rotation := initial
	return config.NewScheduleEditor(loader, boards, func(scheduling config.SchedulingConfig, power config.PowerManagementConfig) (func(func()), error) {
		powerPlan, err := scheduler.NewPowerSchedule(scheduling, power, defaultBrightness)
		if err != nil {
			return nil, err
		}
		if initial.Matches(scheduling) {
			rotation = initial
		} else if !rotation.Matches(scheduling) {
			next, err := compiler.Compile(scheduling, true)
			if err != nil {
				return nil, err
			}
			rotation = next
		}
		plan := scheduler.SchedulePlan{Rotation: rotation, Power: powerPlan}
		return func(applied func()) { plans.Submit(plan, applied) }, nil
	})
}

func initializeRotation(ctx context.Context, appConfig *config.RootConfig, selected plugins.PluginList, power *scheduler.PowerController, report plugins.StartupErrorReporter, done plugins.StartupItemDone) (scheduler.StartupRotation, *scheduler.ScheduleCompiler, error) {
	pluginData := plugins.LoadPlugins(selected, appConfig.Plugins, report, done)
	slog.Info("plugins loaded")

	dims := types.BoardDimensions{
		Width:  appConfig.Display.Width,
		Height: appConfig.Display.Height,
	}
	loadedDatasources := plugins.LoadDatasources(pluginData, appConfig.Datasources, report, done)
	alertBoards, err := plugins.LoadAlertBoards(pluginData, appConfig.AlertBoards, loadedDatasources, dims, done)
	if err != nil {
		return scheduler.StartupRotation{}, nil, err
	}
	alertQueue := scheduler.NewAlertQueue(alertBoards, loadedDatasources)
	scheduler.StartDatasourcePower(ctx, power, loadedDatasources)
	datasourceMap := plugins.StartDatasources(ctx, loadedDatasources, report, done)
	alertQueue = alertQueue.KeepStarted(datasourceMap)
	slog.Info("datasources started")

	boards := plugins.LoadBoards(pluginData, appConfig.Boards, report, done)
	plugins.WireDatasources(boards, datasourceMap, report)
	initializedBoards := plugins.InitBoards(boards, dims, report, done)
	compiler := scheduler.NewScheduleCompiler(appConfig.Boards, initializedBoards, appConfig.Datasources, loadedDatasources, datasourceMap)
	plan, err := compiler.Compile(appConfig.Scheduling, false)
	if err != nil {
		return scheduler.StartupRotation{}, nil, err
	}
	return scheduler.StartupRotation{
		Boards: initializedBoards,
		Plan:   plan,
		Alerts: alertQueue,
	}, compiler, nil
}
