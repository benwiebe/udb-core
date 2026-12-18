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
	"sync"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"
)

const (
	configDebounce     = 150 * time.Millisecond
	configPollInterval = 2 * time.Second
)

type liveSettings struct{ scheduling, power any }

func settingsFrom(fields map[string]any) liveSettings {
	return liveSettings{fields["scheduling"], fields["power_management"]}
}

type configRevision = [sha256.Size]byte

// ScheduleEditor serializes config validation and scheduler submissions from
// the browser and the file watcher. Only the scheduler acknowledges applies.
type ScheduleEditor struct {
	loader  *ConfigLoader
	boards  []PlaylistBoardOption
	prepare func(SchedulingConfig, PowerManagementConfig) (func(applied func()), error)

	mu        sync.Mutex
	observed  configRevision
	submitted liveSettings
	rejected  string
	applied   atomic.Pointer[liveSettings]
}

func NewScheduleEditor(loader *ConfigLoader, boards []PlaylistBoardOption, prepare func(SchedulingConfig, PowerManagementConfig) (func(applied func()), error)) *ScheduleEditor {
	initial := settingsFrom(loader.fields)
	editor := &ScheduleEditor{loader: loader, boards: boards, prepare: prepare, observed: loader.revision, submitted: initial}
	editor.applied.Store(&initial)
	return editor
}

// submit records a validated config and queues it for the display loop. The caller holds mu.
func (editor *ScheduleEditor) submit(revision configRevision, settings liveSettings, enqueue func(func())) {
	editor.observed, editor.submitted, editor.rejected = revision, settings, ""
	revisionID := hex.EncodeToString(revision[:6])
	slog.Info("config reload queued", "revision", revisionID)
	enqueue(func() {
		editor.applied.Store(&settings)
		slog.Info("config reload applied", "revision", revisionID)
	})
}

// Watch monitors changes to the file loaded at startup.
func (editor *ScheduleEditor) Watch(ctx context.Context) {
	loader := editor.loader
	logger := slog.With("path", loader.configPath)
	lastReadError := ""
	inspect := func() {
		editor.mu.Lock()
		defer editor.mu.Unlock()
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
		if revision == editor.observed {
			return
		}
		editor.observed, editor.rejected = revision, ""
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
		settings := settingsFrom(fields)
		if ctx.Err() != nil || reflect.DeepEqual(settings, editor.submitted) {
			return
		}
		enqueue, err := editor.prepare(candidate.Scheduling, candidate.PowerManagement)
		if err != nil {
			editor.rejected = err.Error()
			editLogger.Warn("config reload rejected", "err", err)
			return
		}
		editor.submit(revision, settings, enqueue)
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
