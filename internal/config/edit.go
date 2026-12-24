package config

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
)

type ConfigEditStatus struct {
	Applied       bool     `json:"applied"`
	ReloadError   string   `json:"reloadError,omitempty"`
	RestartFields []string `json:"restartFields,omitempty"`
	Warning       string   `json:"warning,omitempty"`
	UnknownFields []string `json:"unknownFields,omitempty"`
}

func (editor *ScheduleEditor) editStatus(fields map[string]any, revision configRevision, applied *appliedConfig) ConfigEditStatus {
	status := ConfigEditStatus{RestartFields: editor.loader.restartFields(fields), UnknownFields: unknownConfigFields(fields)}
	if revision == editor.observed {
		status.ReloadError = editor.rejected
	}
	status.Applied = len(status.RestartFields) == 0 && reflect.DeepEqual(settingsFrom(fields), applied.settings)
	return status
}

// readForSave verifies the caller is editing the current document. The caller holds mu.
func (editor *ScheduleEditor) readForSave(expected string) (*RootConfig, map[string]any, []byte, configRevision, error) {
	data, err := os.ReadFile(editor.loader.configPath)
	if err != nil {
		return nil, nil, nil, configRevision{}, ErrConfigUnreadable
	}
	revision := sha256.Sum256(data)
	if expected != etag(revision) {
		return nil, nil, nil, revision, ErrConfigChanged
	}
	cfg, fields, err := parseConfig(data)
	if err != nil {
		return nil, nil, nil, revision, ErrConfigUnreadable
	}
	if restart := editor.loader.restartFields(fields); len(restart) > 0 {
		return nil, nil, nil, revision, fmt.Errorf("%w (%s)", ErrConfigRestart, strings.Join(restart, ", "))
	}
	return cfg, fields, data, revision, nil
}

// commitEdit validates the complete candidate, persists it, then submits it. The caller holds mu.
func (editor *ScheduleEditor) commitEdit(ctx context.Context, data []byte, before configRevision, invalid error) (*RootConfig, map[string]any, configRevision, string, error) {
	cfg, fields, err := parseConfig(data)
	if err != nil {
		return nil, nil, before, "", fmt.Errorf("%w: %v", invalid, err)
	}
	settings := settingsFrom(fields)
	// A rejected external edit can be repaired back to the last submitted settings.
	changed := !reflect.DeepEqual(settings, editor.submitted)
	var prepared PreparedConfig
	if changed {
		prepared, err = editor.prepare(ctx, cfg)
		if err != nil {
			return nil, nil, before, "", fmt.Errorf("%w: %v", invalid, err)
		}
	}
	durability, err := replaceConfig(ctx, editor.loader.configPath, data, before)
	if err != nil {
		if changed && prepared.Discard != nil {
			prepared.Discard()
		}
		return nil, nil, before, "", err
	}
	revision := sha256.Sum256(data)
	if changed {
		editor.submit(revision, settings, prepared)
	} else {
		editor.observed, editor.rejected = revision, ""
	}
	warning := ""
	if durability != nil {
		slog.Warn("config directory sync failed after saving config", "err", durability)
		warning = "Configuration saved, but the filesystem could not confirm the write was durable."
	}
	return cfg, fields, revision, warning, nil
}

func setConfigField(object map[string]json.RawMessage, name string, value json.RawMessage) {
	for key := range object {
		if strings.EqualFold(key, name) {
			delete(object, key)
		}
	}
	if value != nil {
		object[name] = value
	}
}

// replaceConfig reports directory sync failures separately because the rename
// has already committed the contents in that case.
func replaceConfig(ctx context.Context, path string, data []byte, expected configRevision) (durability error, failure error) {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(target)
	if err != nil {
		return nil, err
	}
	parent := filepath.Dir(target)
	dir, err := os.Open(parent)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	tmp, err := os.CreateTemp(parent, ".udb-config-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if _, err := tmp.Write(data); err != nil {
		return nil, err
	}
	if err := tmp.Chmod(info.Mode().Perm()); err != nil {
		return nil, err
	}
	if err := tmp.Sync(); err != nil {
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	latest, err := os.ReadFile(path)
	if err != nil || sha256.Sum256(latest) != expected {
		return nil, ErrConfigChanged
	}
	if destination, err := filepath.EvalSymlinks(path); err != nil || destination != target {
		return nil, ErrConfigChanged
	}
	if err := os.Rename(tmp.Name(), target); err != nil {
		return nil, err
	}
	return dir.Sync(), nil
}

func etag(revision configRevision) string { return fmt.Sprintf(`"%x"`, revision) }
