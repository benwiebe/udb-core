package config

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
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

// WatchSchedule watches the file loaded at startup and submits changes to the
// scheduling and power management sections together.
func (loader *ConfigLoader) WatchSchedule(ctx context.Context, submit func(SchedulingConfig, PowerManagementConfig, string) error) {
	logger := slog.With("path", loader.configPath)
	observed := loader.revision
	scheduling := loader.fields["scheduling"]
	power := loader.fields["power_management"]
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
		if restart := loader.restartFields(fields); len(restart) > 0 {
			editLogger.Info("config reload requires restart", "fields", restart)
			return
		}
		if ctx.Err() != nil || (reflect.DeepEqual(fields["scheduling"], scheduling) && reflect.DeepEqual(fields["power_management"], power)) {
			return
		}
		if err := submit(candidate.Scheduling, candidate.PowerManagement, revisionID); err != nil {
			editLogger.Warn("config reload rejected", "err", err)
			return
		}
		scheduling = fields["scheduling"]
		power = fields["power_management"]
	}
	err := watchFile(ctx, loader.configPath, inspect)
	// kqueue enumerates children when opening a directory watch. An editor
	// can rename a temporary file before the watcher gets to stat it.
	if errors.Is(err, os.ErrNotExist) && ctx.Err() == nil {
		err = watchFile(ctx, loader.configPath, inspect)
	}
	if err != nil && ctx.Err() == nil {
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

func (loader *ConfigLoader) restartFields(fields map[string]any) []string {
	var changed []string
	for _, field := range []string{"display", "plugins", "datasources", "boards", "alert_boards", "management"} {
		if !reflect.DeepEqual(loader.fields[field], fields[field]) {
			changed = append(changed, field)
		}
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
