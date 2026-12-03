package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/display"
	"github.com/benwiebe/udb-core/internal/plugins"
	"github.com/benwiebe/udb-core/internal/scheduler"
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

	splash := display.StartupSplash(appConfig.Display.Width, appConfig.Display.Height)
	err = scheduler.RunWithSplash(ctx, displayInstance, powerSchedule, splash, func(report plugins.StartupErrorReporter) ([]plugins.BoardEntry, *scheduler.PlaylistSchedule, error) {
		return initializeRotation(ctx, appConfig, report)
	})
	if err != nil {
		return 1
	}
	return 0
}

func initializeRotation(ctx context.Context, appConfig *config.RootConfig, report plugins.StartupErrorReporter) ([]plugins.BoardEntry, *scheduler.PlaylistSchedule, error) {
	pluginData := plugins.LoadPlugins(appConfig.Plugins, report)
	slog.Info("plugins loaded")

	datasourceMap := plugins.LoadDatasources(pluginData, appConfig.Datasources, report)
	datasourceMap = plugins.StartDatasources(ctx, datasourceMap, report)
	slog.Info("datasources started")

	dims := types.BoardDimensions{
		Width:  appConfig.Display.Width,
		Height: appConfig.Display.Height,
	}

	boards := plugins.LoadBoards(pluginData, appConfig.Boards, report)
	plugins.WireDatasources(boards, datasourceMap, report)
	initializedBoards := plugins.InitBoards(boards, dims, report)
	playlists, err := scheduler.NewPlaylistSchedule(appConfig.Scheduling, appConfig.Boards, initializedBoards)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid playlist schedule: %w", err)
	}
	return initializedBoards, playlists, nil
}
