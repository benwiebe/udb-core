package main

import (
	"context"
	"fmt"
	"image"
	"log/slog"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/display"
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

	displayInstance, err := display.NewScheduledDisplay(appConfig.Display, powerSchedule != nil && powerSchedule.HasOffHours())
	if err != nil {
		slog.Error("failed to initialize display", "err", err)
		return 1
	}
	defer displayInstance.CloseDisplay()

	registered := udblibrary.Registered()
	total := len(registered) + len(appConfig.Datasources) + len(appConfig.Boards)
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
	err = scheduler.RunWithSplash(ctx, displayInstance, powerSchedule, splash, updates, func(report plugins.StartupErrorReporter) ([]plugins.BoardEntry, *scheduler.PlaylistSchedule, *scheduler.BoardOverrideSchedule, error) {
		return initializeRotation(ctx, appConfig, registered, report, done)
	})
	if err != nil {
		return 1
	}
	return 0
}

func initializeRotation(ctx context.Context, appConfig *config.RootConfig, registered plugins.PluginList, report plugins.StartupErrorReporter, done plugins.StartupItemDone) ([]plugins.BoardEntry, *scheduler.PlaylistSchedule, *scheduler.BoardOverrideSchedule, error) {
	pluginData := plugins.LoadPlugins(registered, appConfig.Plugins, report, done)
	slog.Info("plugins loaded")

	loadedDatasources := plugins.LoadDatasources(pluginData, appConfig.Datasources, report, done)
	datasourceMap := plugins.StartDatasources(ctx, loadedDatasources, report, done)
	slog.Info("datasources started")

	dims := types.BoardDimensions{
		Width:  appConfig.Display.Width,
		Height: appConfig.Display.Height,
	}

	boards := plugins.LoadBoards(pluginData, appConfig.Boards, report, done)
	plugins.WireDatasources(boards, datasourceMap, report)
	initializedBoards := plugins.InitBoards(boards, dims, report, done)
	playlists, err := scheduler.NewPlaylistSchedule(appConfig.Scheduling, appConfig.Boards, initializedBoards)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("invalid playlist schedule: %w", err)
	}
	overrides, err := scheduler.NewBoardOverrideSchedule(appConfig.Scheduling.BoardOverrides, appConfig.Boards,
		initializedBoards, appConfig.Datasources, loadedDatasources, datasourceMap)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("invalid board override schedule: %w", err)
	}
	return initializedBoards, playlists, overrides, nil
}
