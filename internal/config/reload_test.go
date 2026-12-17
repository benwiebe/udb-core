package config

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type reloadLogs chan string

func (logs reloadLogs) Write(p []byte) (int, error) {
	logs <- string(p)
	return len(p), nil
}

func TestWatchSchedulingRecoversAndAppliesAtomicSaves(t *testing.T) {
	logs := make(reloadLogs, 32)
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	path := filepath.Join(t.TempDir(), "config.json")
	save := func(body string) {
		t.Helper()
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, path); err != nil {
			t.Fatal(err)
		}
	}
	const initial = `{"display":{"width":64},"boards":[{"id":"clock","config":{"a":1,"b":2}}]}`
	save(initial)
	loader := NewConfigLoaderWithPath(path)
	if err := loader.Load(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	edits := make(chan string, 32)
	done := make(chan struct{})
	go func() {
		defer close(done)
		loader.WatchScheduling(ctx, func(cfg SchedulingConfig, _ string) error {
			edits <- cfg.DefaultPlaylist
			if cfg.DefaultPlaylist == "invalid" {
				return errors.New("unknown playlist")
			}
			return nil
		})
	}()
	defer func() {
		cancel()
		<-done
	}()
	assertEdit := func(want string) {
		t.Helper()
		select {
		case got := <-edits:
			if got != want {
				t.Fatalf("submitted playlist %q, want %q", got, want)
			}
		case <-ctx.Done():
			t.Fatalf("timed out waiting for playlist %q", want)
		}
	}
	assertLog := func(want string) {
		t.Helper()
		select {
		case message := <-logs:
			if !strings.Contains(message, want) {
				t.Fatalf("got log %q, want %q", message, want)
			}
		case <-ctx.Done():
			t.Fatalf("timed out waiting for log %q", want)
		}
	}
	// This save can happen before the watcher starts, and also reorders raw JSON keys.
	const first = `{"display":{"width":64},"boards":[{"id":"clock","config":{"b":2,"a":1}}],"scheduling":{"default_playlist":"first"}}`
	save(first)
	assertEdit("first")
	if err := os.WriteFile(path, []byte(initial+" false"), 0o600); err != nil {
		t.Fatal(err)
	}
	assertLog("config reload rejected")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	assertLog("config reload deferred")
	save(strings.Replace(first, `"first"`, `"invalid"`, 1))
	assertEdit("invalid")
	assertLog("unknown playlist")
	save(strings.ReplaceAll(strings.Replace(first, `"first"`, `"mixed"`, 1), "64", "32"))
	assertLog("fields=[display]")
	// The same effective schedule is saved again after the rejected edit.
	save(first + "\n")
	select {
	case duplicate := <-edits:
		t.Fatalf("submitted duplicate schedule %q", duplicate)
	case <-time.After(2 * configDebounce):
	}
	// Removing scheduling is also a live edit and reverts to the board rotation.
	save(initial)
	assertEdit("")
	select {
	case extra := <-edits:
		t.Fatalf("unexpected submission after recovery: %q", extra)
	default:
	}
}

func TestTimezoneReloadRequiresRestartWithPowerWindows(t *testing.T) {
	for _, power := range []string{
		`{"off_hours":[{"start":"09:00","end":"10:00"}]}`,
		`{"brightness_schedule":[{"start":"09:00","end":"10:00","brightness":30}]}`,
	} {
		initial := `{"scheduling":{"timezone":"UTC"},"power_management":` + power + `}`
		startup, fields, err := parseConfig([]byte(initial))
		if err != nil {
			t.Fatal(err)
		}
		loader := ConfigLoader{config: startup, fields: fields}
		candidate, fields, err := parseConfig([]byte(strings.Replace(initial, "UTC", "America/Toronto", 1)))
		if err != nil {
			t.Fatal(err)
		}
		if got := loader.restartFields(candidate, fields); len(got) != 1 || got[0] != "scheduling.timezone" {
			t.Fatalf("restart fields for %s = %v", power, got)
		}
	}
}
