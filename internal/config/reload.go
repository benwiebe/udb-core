package config

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/fsnotify/fsnotify"
)

const (
	configDebounce     = 150 * time.Millisecond
	configPollInterval = 2 * time.Second
)

// WatchScheduling watches the file loaded at startup. It submits only live
// scheduling changes, and keeps watching after a rejected edit.
func (loader *ConfigLoader) WatchScheduling(ctx context.Context, submit func(SchedulingConfig, string) error) {
	logger := slog.With("path", loader.configPath)
	observed := loader.revision
	scheduling := loader.fields["scheduling"]
	lastReadError := ""
	inspect := func() {
		data, err := os.ReadFile(loader.configPath)
		if err != nil {
			if lastReadError != err.Error() {
				logger.Warn("config reload deferred", "err", err)
				lastReadError = err.Error()
			}
			return
		}
		lastReadError = ""
		revision := sha256.Sum256(data)
		if revision == observed {
			return
		}
		observed = revision
		revisionID := hex.EncodeToString(revision[:6])
		editLogger := logger.With("revision", revisionID)
		candidate, fields, err := parseConfig(data)
		if err != nil {
			editLogger.Warn("config reload rejected", "err", err)
			return
		}
		if restart := loader.restartFields(candidate, fields); len(restart) > 0 {
			editLogger.Info("config reload requires restart", "fields", restart)
			return
		}
		if reflect.DeepEqual(fields["scheduling"], scheduling) || ctx.Err() != nil {
			return
		}
		if err := submit(candidate.Scheduling, revisionID); err != nil {
			editLogger.Warn("config reload rejected", "err", err)
			return
		}
		scheduling = fields["scheduling"]
	}
	if err := watchFile(ctx, loader.configPath, inspect); err != nil {
		logger.Warn("config notifications unavailable, polling for changes", "err", err)
		ticker := time.NewTicker(configPollInterval)
		defer ticker.Stop()
		inspect()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				inspect()
			}
		}
	}
}

func (loader *ConfigLoader) restartFields(candidate *RootConfig, fields map[string]any) []string {
	var changed []string
	for _, field := range []string{"display", "plugins", "datasources", "boards", "alert_boards", "power_management"} {
		if !reflect.DeepEqual(loader.fields[field], fields[field]) {
			changed = append(changed, field)
		}
	}
	power := loader.config.PowerManagement
	if (len(power.OffHours) != 0 || len(power.BrightnessSchedule) != 0) &&
		candidate.Scheduling.Timezone != loader.config.Scheduling.Timezone {
		changed = append(changed, "scheduling.timezone")
	}
	return changed
}

func watchFile(ctx context.Context, path string, inspect func()) error {
	parent := filepath.Dir(path)
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer watcher.Close()
	if err := watcher.Add(parent); err != nil {
		return err
	}
	// Read again after adding the watch to catch edits during startup.
	timer := time.NewTimer(configDebounce)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
			inspect()
		case event, ok := <-watcher.Events:
			if !ok {
				return fmt.Errorf("watch for %s closed", parent)
			}
			if event.Name == parent && (event.Has(fsnotify.Remove) || event.Has(fsnotify.Rename)) {
				return fmt.Errorf("config directory %s was moved or removed", parent)
			}
			if event.Name == path {
				timer.Reset(configDebounce)
			}
		case err, ok := <-watcher.Errors:
			if !ok {
				return fmt.Errorf("watch for %s closed", parent)
			}
			return err
		}
	}
}
