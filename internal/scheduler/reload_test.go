package scheduler

import (
	"context"
	"encoding/json"
	"image"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/plugins"
	"github.com/benwiebe/udb-plugin-library/render"
	"github.com/benwiebe/udb-plugin-library/types"
)

func testReloadPlan(t *testing.T, boards []plugins.BoardEntry, id string) SchedulePlan {
	t.Helper()
	compiler := NewScheduleCompiler(playlistBoardConfigs(boards), boards, nil, nil, nil)
	plan, err := compiler.Compile(config.SchedulingConfig{
		DefaultPlaylist: "next",
		Playlists:       []config.PlaylistConfig{{ID: "next", Boards: []config.PlaylistBoardConfig{{Board: id}}}},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	return SchedulePlan{Rotation: plan}
}

func TestReloadInterruptsUnlimitedBoardAndWaitsForInFlightRender(t *testing.T) {
	for _, blocked := range []bool{false, true} {
		name := "holding a frame"
		if blocked {
			name = "inside plugin render"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now().UTC()
				next := image.NewGray(image.Rect(0, 0, 1, 1))
				d := &alertTestDisplay{labels: map[image.Image]string{blankImg: "old", next: "new"}}
				unblock := make(chan struct{})
				old := &fakeDynamicBoard{frameFor: func(types.RenderContext) time.Duration {
					if blocked {
						<-unblock
					}
					return time.Hour
				}}
				boards := []plugins.BoardEntry{makeEntry(old, 0), makeEntry(&fakeSequenceBoard{
					frames: types.Animation{{Img: next, Duration: time.Hour}},
				}, 60)}
				boards[0].Config.ID, boards[1].Config.ID = "old", "new"
				updates := NewScheduleUpdates()
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				go func() {
					r := boardRotation{display: d, reload: &rotationReload{updates: updates}}
					r.run(ctx, boards, nil, nil)
				}()
				synctest.Wait()
				time.Sleep(time.Second)
				applied := false
				if blocked {
					updates.Submit(SchedulePlan{}, func() { t.Error("scheduler applied a superseded plan") })
				}
				updates.Submit(testReloadPlan(t, boards, "new"), func() { applied = true })
				synctest.Wait()
				if blocked && (applied || len(d.events) != 0) {
					t.Errorf("scheduler acknowledged while old render was in progress: %v", d.events)
				}
				close(unblock)
				synctest.Wait()
				if !applied {
					t.Error("reload was never acknowledged")
				}
				want := []displayEvent{{"new", start.Add(time.Second)}}
				if !blocked {
					want = append([]displayEvent{{"old", start}}, want...)
				}
				if !slices.Equal(d.events, want) {
					t.Fatalf("frames %v, want %v", d.events, want)
				}
			})
		})
	}
}

func TestReloadLetsActiveAlertFinishAndKeepsQueuedAlerts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now().UTC()
		alertFrame, next := image.NewGray(image.Rect(0, 0, 1, 1)), image.NewGray(image.Rect(0, 0, 1, 1))
		d := &alertTestDisplay{labels: map[image.Image]string{blankImg: "old", alertFrame: "alert", next: "new"}}
		board := &testAlertBoard{render: render.StillAlert(alertFrame)}
		queue, source := testAlertQueue(board)
		boards := []plugins.BoardEntry{makeEntry(&fakeDynamicBoard{frameDuration: time.Hour}, 0), makeEntry(&fakeSequenceBoard{
			frames: types.Animation{{Img: next, Duration: time.Hour}},
		}, 60)}
		boards[0].Config.ID, boards[1].Config.ID = "old", "new"
		updates := NewScheduleUpdates()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			r := boardRotation{display: d, alerts: queue, reload: &rotationReload{updates: updates}}
			r.run(ctx, boards, nil, nil)
		}()
		synctest.Wait()
		if !source.publish(testEvent(2*time.Second, time.Minute, `1`)) {
			t.Fatal("first alert rejected")
		}
		synctest.Wait()
		applied := make(chan time.Time, 1)
		updates.Submit(testReloadPlan(t, boards, "new"), func() { applied <- time.Now().UTC() })
		if !source.publish(testEvent(2*time.Second, time.Minute, `2`)) {
			t.Fatal("queued alert rejected during reload")
		}
		time.Sleep(time.Second)
		select {
		case <-applied:
			t.Fatal("reload preempted an active alert")
		default:
		}
		time.Sleep(4 * time.Second)
		cancel()
		<-done
		want := []displayEvent{{"old", start}, {"alert", start}, {"alert", start.Add(2 * time.Second)}, {"new", start.Add(4 * time.Second)}}
		if !slices.Equal(d.events, want) || !slices.Equal(board.events, []string{"1", "2"}) {
			t.Fatalf("frames %v, want %v and both events, got %v", d.events, want, board.events)
		}
		select {
		case at := <-applied:
			if !at.Equal(start.Add(2 * time.Second)) {
				t.Errorf("reload applied at %v, expected between alerts", at)
			}
		default:
			t.Error("reload was never acknowledged")
		}
	})
}

func TestReloadDuringOffHoursAppliesForNextWake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now().UTC()
		power := testOffHours(t, "UTC", config.WeeklyWindowConfig{Start: "00:00", End: "00:01"})
		next := image.NewGray(image.Rect(0, 0, 1, 1))
		d := &alertTestDisplay{labels: map[image.Image]string{blankImg: "old", next: "new"}}
		boards := []plugins.BoardEntry{makeEntry(&fakeSequenceBoard{
			frames: types.Animation{{Img: next, Duration: time.Hour}},
		}, 60)}
		compiler := NewScheduleCompiler(nil, nil, nil, nil, nil)
		empty, err := compiler.CompileRotation(config.SchedulingConfig{}, nil, nil, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		replacement, err := compiler.CompileRotation(config.SchedulingConfig{}, playlistBoardConfigs(boards), boards, nil, true)
		if err != nil {
			t.Fatal(err)
		}
		updates := NewScheduleUpdates()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			done <- RunWithSplash(ctx, d, NewPowerController(power), func(bool, bool) image.Image { return blankImg }, nil, updates,
				func(plugins.StartupErrorReporter) (StartupRotation, error) {
					return StartupRotation{Plan: empty, AllowEmpty: true}, nil
				})
		}()
		synctest.Wait()
		applied := false
		updates.Submit(SchedulePlan{Rotation: replacement}, func() { applied = true })
		synctest.Wait()
		if !applied {
			t.Error("reload was not acknowledged during off-hours")
		}
		time.Sleep(time.Minute + time.Second)
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		want := []displayEvent{{"sleep", start}, {"wake", start.Add(time.Minute)}, {"new", start.Add(time.Minute)}}
		if !slices.Equal(d.events, want) {
			t.Fatalf("frames %v, want %v", d.events, want)
		}
	})
}

func TestReloadReplacesFallbackWithoutScheduleChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now().UTC()
		next := image.NewGray(image.Rect(0, 0, 1, 1))
		d := &alertTestDisplay{labels: map[image.Image]string{blankImg: "old", next: "new"}}
		oldBoards := []plugins.BoardEntry{makeEntry(&fakeDynamicBoard{frameDuration: time.Hour}, 0)}
		newBoards := []plugins.BoardEntry{makeEntry(&fakeSequenceBoard{
			frames: types.Animation{{Img: next, Duration: time.Hour}},
		}, 60)}
		compiler := NewScheduleCompiler(nil, nil, nil, nil, nil)
		compile := func(boards []plugins.BoardEntry) RotationPlan {
			plan, err := compiler.CompileRotation(config.SchedulingConfig{}, playlistBoardConfigs(boards), boards, nil, false)
			if err != nil {
				t.Fatal(err)
			}
			return plan
		}
		initial, replacement := compile(oldBoards), compile(newBoards)
		updates := NewScheduleUpdates()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			r := boardRotation{display: d, reload: &rotationReload{updates: updates, current: &initial}}
			r.run(ctx, nil, nil, nil)
		}()
		synctest.Wait()
		time.Sleep(time.Second)
		updates.Submit(SchedulePlan{Rotation: replacement}, nil)
		synctest.Wait()
		want := []displayEvent{{"old", start}, {"new", start.Add(time.Second)}}
		if !slices.Equal(d.events, want) {
			t.Fatalf("frames %v, want %v", d.events, want)
		}
	})
}

func TestReloadAppliesRecoveredSchedulingProviderWithSameBoards(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		readyFrame := image.NewGray(image.Rect(0, 0, 1, 1))
		d := &alertTestDisplay{labels: map[image.Image]string{blankImg: "fallback", readyFrame: "override"}}
		boards := []plugins.BoardEntry{
			makeEntry(&fakeDynamicBoard{frameDuration: time.Hour}, 0),
			makeEntry(&fakeSequenceBoard{frames: types.Animation{{Img: readyFrame, Duration: time.Hour}}}, 60),
		}
		boards[0].Config.ID, boards[1].Config.ID = "fallback", "override"
		settings := config.SchedulingConfig{BoardOverrides: []config.BoardOverrideConfig{{
			Board: "override",
			When:  config.ConditionConfig{Datasource: "feed", Field: "away", Equals: json.RawMessage(`true`)},
		}}}
		feed := &factDatasource{}
		feed.setFact("away", types.SchedulingFact{Value: true, ValidUntil: time.Now().Add(time.Minute)})
		configured := config.DatasourcesConfig{{Id: "feed"}}
		loaded := map[string]types.Datasource{"feed": feed}
		compile := func(started map[string]types.Datasource) RotationPlan {
			t.Helper()
			compiler := NewRuntimeScheduleCompiler(configured, loaded, started)
			plan, err := compiler.CompileRotation(settings, playlistBoardConfigs(boards), boards, nil, false)
			if err != nil {
				t.Fatal(err)
			}
			return plan
		}
		initial, recovered := compile(nil), compile(loaded)
		updates := NewScheduleUpdates()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			r := boardRotation{display: d, reload: &rotationReload{updates: updates, current: &initial}}
			r.run(ctx, nil, nil, nil)
		}()
		synctest.Wait()
		applied := false
		updates.Submit(SchedulePlan{Rotation: recovered}, func() { applied = true })
		synctest.Wait()
		if !applied || len(d.events) != 2 || d.events[0].name != "fallback" || d.events[1].name != "override" {
			t.Fatalf("applied = %t, display events = %v, want a handoff from fallback to override", applied, d.events)
		}
	})
}
