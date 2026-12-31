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

type liveSettings struct{ scheduling, power, boards, alerts any }

func settingsFrom(fields map[string]any) liveSettings {
	return liveSettings{fields["scheduling"], fields["power_management"], fields["boards"], fields["alert_boards"]}
}

type configRevision = [sha256.Size]byte

type PreparedConfig struct {
	Boards []PlaylistBoardOption
	// Datasources replaces the runtime catalog during reconciliation, even if
	// the newly available source exposes an error in the saved schedule.
	Datasources []BoardDatasourceOption
	Submit      func(applied func())
	Discard     func()
}

type appliedConfig struct {
	settings liveSettings
	boards   []PlaylistBoardOption
}

// ScheduleEditor serializes config validation and scheduler submissions from
// the browser and the file watcher. Only the scheduler acknowledges applies.
type ScheduleEditor struct {
	loader  *ConfigLoader
	catalog BoardCatalog
	prepare func(context.Context, *RootConfig) (PreparedConfig, error)

	mu        sync.Mutex
	observed  configRevision
	submitted liveSettings
	rejected  string
	applied   atomic.Pointer[appliedConfig]
}

func NewScheduleEditor(loader *ConfigLoader, catalog BoardCatalog, boards []PlaylistBoardOption, prepare func(*RootConfig) (PreparedConfig, error)) *ScheduleEditor {
	return NewScheduleEditorWithContext(loader, catalog, boards, func(_ context.Context, cfg *RootConfig) (PreparedConfig, error) { return prepare(cfg) })
}

func NewScheduleEditorWithContext(loader *ConfigLoader, catalog BoardCatalog, boards []PlaylistBoardOption, prepare func(context.Context, *RootConfig) (PreparedConfig, error)) *ScheduleEditor {
	initial := settingsFrom(loader.fields)
	editor := &ScheduleEditor{loader: loader, catalog: catalog, prepare: prepare, observed: loader.revision, submitted: initial}
	editor.applied.Store(&appliedConfig{initial, boards})
	return editor
}

// Reconcile serializes a runtime recovery with browser saves and file reloads.
// The caller prepares from the latest submitted plan while holding this lock;
// the scheduler acknowledges the recovered plan independently of file writes.
func (editor *ScheduleEditor) Reconcile(prepare func() (PreparedConfig, error)) error {
	editor.mu.Lock()
	defer editor.mu.Unlock()
	prepared, err := prepare()
	if prepared.Datasources != nil {
		editor.catalog.Datasources = prepared.Datasources
	}
	if err != nil {
		return err
	}
	if prepared.Submit == nil {
		return errors.New("recovery did not provide a scheduler submission")
	}
	settings := editor.submitted
	prepared.Submit(func() {
		editor.applied.Store(&appliedConfig{settings, prepared.Boards})
	})
	return nil
}

// submit records a validated config and queues it for the display loop. The caller holds mu.
func (editor *ScheduleEditor) submit(revision configRevision, settings liveSettings, prepared PreparedConfig) {
	editor.observed, editor.submitted, editor.rejected = revision, settings, ""
	revisionID := hex.EncodeToString(revision[:6])
	slog.Info("config reload queued", "revision", revisionID)
	prepared.Submit(func() {
		editor.applied.Store(&appliedConfig{settings, prepared.Boards})
		slog.Info("config reload applied", "revision", revisionID)
	})
}

// Watch monitors changes to the file loaded at startup.
func (editor *ScheduleEditor) Watch(ctx context.Context) {
	loader := editor.loader
	logger := slog.With("path", loader.configPath)
	lastReadError := ""
	var lastWarnedRevision configRevision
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
		if revision != lastWarnedRevision {
			for _, field := range unknownConfigFields(fields) {
				editLogger.Warn("unknown configuration field ignored", "field", field)
			}
			lastWarnedRevision = revision
		}
		if restart := loader.restartFields(fields); len(restart) > 0 {
			editLogger.Info("config reload requires restart", "fields", restart)
			return
		}
		settings := settingsFrom(fields)
		if ctx.Err() != nil || reflect.DeepEqual(settings, editor.submitted) {
			return
		}
		prepared, err := editor.prepare(ctx, candidate)
		if err != nil {
			editor.rejected = err.Error()
			editLogger.Warn("config reload rejected", "err", err)
			return
		}
		editor.submit(revision, settings, prepared)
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
	for _, field := range []string{"display", "plugins", "datasources", "management", "startup", "rendering"} {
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
	// A directory watch does not see changes made at a symlink's target.
	poll := time.NewTicker(configPollInterval)
	defer poll.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
			inspect()
		case <-poll.C:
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
