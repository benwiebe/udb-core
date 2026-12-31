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
	if line := string(p); !strings.Contains(line, "config reload queued") && !strings.Contains(line, "config reload applied") {
		logs <- line
	}
	return len(p), nil
}

func TestWatchFileFindsChangesAtSymlinkTarget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	target := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(target, []byte("initial"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	reads := make(chan string, 4)
	done := make(chan error, 1)
	go func() {
		done <- watchFile(ctx, path, func() {
			data, err := os.ReadFile(path)
			if err == nil {
				select {
				case reads <- string(data):
				case <-ctx.Done():
				}
			}
		})
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-reads:
	case <-ctx.Done():
		t.Fatal("watch did not read the original config")
	}
	if err := os.WriteFile(target, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case data := <-reads:
			if data == "changed" {
				return
			}
		case <-ctx.Done():
			t.Fatal("watch did not read the updated symlink target")
		}
	}
}

func TestWatchScheduleRecoversAndAppliesAtomicSaves(t *testing.T) {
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
	type edit struct {
		cfg    SchedulingConfig
		power  PowerManagementConfig
		boards BoardsConfig
		alerts []AlertBoardConfig
	}
	edits := make(chan edit, 32)
	done := make(chan struct{})
	go func() {
		defer close(done)
		NewScheduleEditor(loader, BoardCatalog{}, nil, func(cfg *RootConfig) (PreparedConfig, error) {
			edits <- edit{cfg.Scheduling, cfg.PowerManagement, cfg.Boards, cfg.AlertBoards}
			if cfg.Scheduling.DefaultPlaylist == "invalid" {
				return PreparedConfig{}, errors.New("unknown playlist")
			}
			return PreparedConfig{Submit: func(applied func()) { applied() }}, nil
		}).Watch(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()
	assertEdit := func(want string) edit {
		t.Helper()
		select {
		case got := <-edits:
			if got.cfg.DefaultPlaylist != want {
				t.Fatalf("submitted playlist %q, want %q", got.cfg.DefaultPlaylist, want)
			}
			return got
		case <-ctx.Done():
			t.Fatalf("timed out waiting for playlist %q", want)
			return edit{}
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
		t.Fatalf("submitted duplicate schedule %+v", duplicate)
	case <-time.After(2 * configDebounce):
	}
	// Removing scheduling is also a live edit and reverts to the board rotation.
	save(initial)
	assertEdit("")
	select {
	case extra := <-edits:
		t.Fatalf("unexpected submission after recovery: %+v", extra)
	default:
	}
	const withPower = `{"display":{"width":64},"boards":[{"id":"clock","config":{"a":1,"b":2}}],"power_management":{"off_hours":[{"start":"10:00","end":"18:00"}]}}`
	save(withPower)
	if got := assertEdit(""); len(got.power.OffHours) != 1 || got.power.OffHours[0].End != "18:00" || got.cfg.Timezone != "" {
		t.Fatal("power-only edit was not forwarded")
	}
	withTimezone := strings.Replace(withPower, `"power_management":`, `"scheduling":{"timezone":"America/Toronto"},"power_management":`, 1)
	save(withTimezone)
	if got := assertEdit(""); len(got.power.OffHours) != 1 || got.power.OffHours[0].End != "18:00" || got.cfg.Timezone != "America/Toronto" {
		t.Fatal("timezone edit was not forwarded with the active power windows")
	}
	save(strings.Replace(withTimezone, `"id":"clock"`, `"id":"updated-clock"`, 1))
	if got := assertEdit(""); len(got.boards) != 1 || got.boards[0].ID != "updated-clock" {
		t.Fatalf("board-only edit was not forwarded: %+v", got.boards)
	}
	save(strings.Replace(withTimezone, `"scheduling":`, `"alert_boards":[{"boardId":"flash"}],"scheduling":`, 1))
	if got := assertEdit(""); len(got.alerts) != 1 || got.alerts[0].BoardID != "flash" || got.boards[0].ID != "clock" {
		t.Fatalf("board and alert edit was not forwarded together: %+v, %+v", got.boards, got.alerts)
	}
}

func TestReconcileAcknowledgesLatestSubmittedSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"boards":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	loader := NewConfigLoaderWithPath(path)
	if err := loader.Load(); err != nil {
		t.Fatal(err)
	}
	editor := NewScheduleEditor(loader, BoardCatalog{}, nil, nil)
	pending := liveSettings{scheduling: "pending edit"}
	editor.submitted = pending
	var acknowledge func()
	err := editor.Reconcile(func() (PreparedConfig, error) {
		return PreparedConfig{Boards: []PlaylistBoardOption{{ID: "recovered"}}, Submit: func(applied func()) { acknowledge = applied }}, nil
	})
	if err != nil || acknowledge == nil {
		t.Fatalf("reconcile: %v", err)
	}
	if editor.applied.Load().settings.scheduling == pending.scheduling {
		t.Fatal("recovery was marked applied before handoff")
	}
	acknowledge()
	applied := editor.applied.Load()
	if applied.settings.scheduling != pending.scheduling || len(applied.boards) != 1 || applied.boards[0].ID != "recovered" {
		t.Fatalf("applied %+v", applied)
	}
}
