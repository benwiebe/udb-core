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

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/display"
	"github.com/benwiebe/udb-core/internal/display/host"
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
	slog.Info("config loaded")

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
	displayInstance, closeDisplay, err := display.OpenSession(ctx, appConfig.Display, powerSchedule != nil && powerSchedule.HasOffHours(), socket, func(err error) {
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
	err = scheduler.RunWithSplash(ctx, displayInstance, powerSchedule, splash, updates, func(report plugins.StartupErrorReporter) (scheduler.StartupRotation, error) {
		return initializeRotation(ctx, appConfig, selected, powerSchedule, report, done)
	})
	if err != nil || displayFailed.Load() {
		return 1
	}
	return 0
}

func initializeRotation(ctx context.Context, appConfig *config.RootConfig, selected plugins.PluginList, powerSchedule *scheduler.PowerSchedule, report plugins.StartupErrorReporter, done plugins.StartupItemDone) (scheduler.StartupRotation, error) {
	pluginData := plugins.LoadPlugins(selected, appConfig.Plugins, report, done)
	slog.Info("plugins loaded")

	dims := types.BoardDimensions{
		Width:  appConfig.Display.Width,
		Height: appConfig.Display.Height,
	}
	loadedDatasources := plugins.LoadDatasources(pluginData, appConfig.Datasources, report, done)
	alertBoards, err := plugins.LoadAlertBoards(pluginData, appConfig.AlertBoards, loadedDatasources, dims, done)
	if err != nil {
		return scheduler.StartupRotation{}, err
	}
	alertQueue := scheduler.NewAlertQueue(alertBoards, loadedDatasources)
	scheduler.StartDatasourcePower(ctx, powerSchedule, loadedDatasources)
	datasourceMap := plugins.StartDatasources(ctx, loadedDatasources, report, done)
	alertQueue = alertQueue.KeepStarted(datasourceMap)
	slog.Info("datasources started")

	boards := plugins.LoadBoards(pluginData, appConfig.Boards, report, done)
	plugins.WireDatasources(boards, datasourceMap, report)
	initializedBoards := plugins.InitBoards(boards, dims, report, done)
	playlists, overrides, err := scheduler.NewSchedules(appConfig.Scheduling, appConfig.Boards,
		initializedBoards, appConfig.Datasources, loadedDatasources, datasourceMap)
	if err != nil {
		return scheduler.StartupRotation{}, err
	}
	return scheduler.StartupRotation{
		Boards:    initializedBoards,
		Playlists: playlists,
		Overrides: overrides,
		Alerts:    alertQueue,
	}, nil
}
