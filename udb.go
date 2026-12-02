package main

import (
	"context"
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
	slog.Info("starting Universal Display Board")

	configLoader := config.NewDefaultConfigLoader()
	if err := configLoader.Load(); err != nil {
		slog.Error("failed to load config", "err", err)
		return
	}
	appConfig := configLoader.GetConfig()
	powerSchedule, err := scheduler.NewPowerSchedule(appConfig.Scheduling, appConfig.PowerManagement, appConfig.Display.Brightness)
	if err != nil {
		slog.Error("invalid schedule", "err", err)
		return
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
		return
	}
	defer displayInstance.CloseDisplay()

	splash := display.StartupSplash(appConfig.Display.Width, appConfig.Display.Height)
	scheduler.RunWithSplash(ctx, displayInstance, powerSchedule, splash, func() ([]plugins.BoardEntry, *scheduler.PlaylistSchedule) {
		return initializeRotation(ctx, appConfig)
	})
}

func initializeRotation(ctx context.Context, appConfig *config.RootConfig) ([]plugins.BoardEntry, *scheduler.PlaylistSchedule) {
	pluginData := plugins.LoadPlugins(appConfig.Plugins)
	slog.Info("plugins loaded")

	datasourceMap := plugins.LoadDatasources(pluginData, appConfig.Datasources)
	datasourceMap = plugins.StartDatasources(ctx, datasourceMap)
	slog.Info("datasources started")

	dims := types.BoardDimensions{
		Width:  appConfig.Display.Width,
		Height: appConfig.Display.Height,
	}

	boards := plugins.LoadBoards(pluginData, appConfig.Boards)
	plugins.WireDatasources(boards, datasourceMap)
	initializedBoards := plugins.InitBoards(boards, dims)

	playlists, err := scheduler.NewPlaylistSchedule(appConfig.Scheduling, appConfig.Boards, initializedBoards)
	if err != nil {
		slog.Error("invalid playlist schedule", "err", err)
		return nil, nil
	}
	if len(initializedBoards) == 0 {
		slog.Warn("no boards to display")
		return nil, nil
	}
	slog.Info("display loop started")
	return initializedBoards, playlists
}
