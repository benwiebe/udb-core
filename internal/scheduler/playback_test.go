package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"testing"
	"testing/synctest"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/plugins"
	"github.com/benwiebe/udb-plugin-library/render"
	"github.com/benwiebe/udb-plugin-library/types"
)

func playbackTestBoards(ids ...string) []plugins.BoardEntry {
	boards := make([]plugins.BoardEntry, len(ids))
	for i, id := range ids {
		boards[i] = makeEntry(&fakeStaticBoard{}, 3)
		boards[i].Name, boards[i].Config.ID = id, id
	}
	return boards
}

func startPlaybackTest(t *testing.T, plan RotationPlan, queue *AlertQueue) (*PlaybackController, *PowerController, *ScheduleUpdates) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	playback, power, plans := NewPlaybackController(), NewPowerController(nil), NewScheduleUpdates()
	done := make(chan error, 1)
	go func() {
		done <- RunWithSplash(ctx, &brightnessTestDisplay{}, power, func(bool, bool) image.Image { return blankImg }, nil, plans,
			func(plugins.StartupErrorReporter) (StartupRotation, error) {
				return StartupRotation{Plan: plan, Alerts: queue, Playback: playback}, nil
			})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	synctest.Wait()
	return playback, power, plans
}

func TestPlaybackSelectsPlaylistOutsideItsWindowAndJumpsToExactVisit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		boards := playbackTestBoards("clock", "repeat", "other", "tail")
		feed := &factDatasource{}
		input := config.DatasourcesConfig{{Id: "feed"}}
		sources := map[string]types.Datasource{"feed": feed}
		compiler := NewRuntimeScheduleCompiler(input, sources, sources)
		scheduling := config.SchedulingConfig{
			Timezone: "UTC", DefaultPlaylist: "daily",
			Playlists: []config.PlaylistConfig{
				{ID: "daily", Boards: []config.PlaylistBoardConfig{{Board: "clock"}}},
				{ID: "evening", Windows: []config.WeeklyWindowConfig{{Start: "20:00", End: "21:00"}},
					When:   &config.ConditionConfig{Datasource: "feed", Field: "away", Equals: json.RawMessage("true")},
					Boards: []config.PlaylistBoardConfig{{Board: "repeat"}, {Board: "other"}, {Board: "repeat"}, {Board: "tail"}}},
			},
		}
		plan, err := compiler.CompileRotation(scheduling, playlistBoardConfigs(boards), boards, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		playback, power, _ := startPlaybackTest(t, plan, nil)
		view := playback.Status()
		request := PlaybackRequest{Mode: PlaybackPlaylist, Revision: view.Revision, Playlist: "evening", DurationSeconds: 10}
		if power.Status().Board != "clock" || !errors.Is(playback.Set(request, true), ErrPlaybackConflict) {
			t.Fatal("inactive playlist should require matching conditions")
		}
		feed.setFact("away", types.SchedulingFact{Value: true, ValidUntil: time.Now().Add(time.Hour)})
		time.Sleep(time.Second)
		synctest.Wait()
		if err := playback.Set(request, true); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := playback.Status(); got.ActivePlaylist == nil || *got.ActivePlaylist != "evening" || got.CurrentVisit == nil || *got.CurrentVisit != 0 {
			t.Fatalf("manual playlist did not start from the first visit: %+v", got)
		}

		visit := 2
		if err := playback.Set(PlaybackRequest{Mode: PlaybackJump, Revision: view.Revision, Playlist: "evening", Visit: &visit}, true); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := playback.Status(); got.CurrentVisit == nil || *got.CurrentVisit != visit || got.JumpPending {
			t.Fatalf("did not select the requested repeated visit: %+v", got)
		}
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if got := power.Status().Board; got != "tail" {
			t.Fatalf("rotation did not continue at the following visit, got %q", got)
		}
		feed.setFact("away", types.SchedulingFact{Value: false, ValidUntil: time.Now().Add(time.Hour)})
		time.Sleep(time.Second)
		synctest.Wait()
		if got := power.Status().Board; got != "clock" || playback.Status().Mode != PlaybackPlaylist {
			t.Fatalf("expected automatic selection while temporary playlist conditions are unmet, got %q", got)
		}
		feed.setFact("away", types.SchedulingFact{Value: true, ValidUntil: time.Now().Add(time.Hour)})
		time.Sleep(time.Second)
		synctest.Wait()
		if got := power.Status().Board; got != "repeat" {
			t.Fatalf("temporary playlist did not resume when conditions matched again, got %q", got)
		}
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if got := power.Status().Board; got != "clock" || playback.Status().Mode != PlaybackAutomatic {
			t.Fatalf("temporary playlist did not expire, got %q", got)
		}
	})
}

func TestPlaybackPinYieldsToAlertsAndOffHours(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		boards := playbackTestBoards("clock", "pinned", "override")
		feed := &factDatasource{}
		alertSource := &testAlertSource{}
		alertBoard := &testAlertBoard{render: render.StillAlert(blankImg)}
		alerts := []plugins.AlertBoardEntry{{
			Board: alertBoard, EventType: testAlertType, Config: config.AlertBoardConfig{Datasource: "alert-source", BoardID: "alert"},
		}}
		feed.setFact("away", types.SchedulingFact{Value: true, ValidUntil: time.Now().Add(time.Hour)})
		sources := map[string]types.Datasource{"feed": feed, "alert-source": alertSource}
		compiler := NewRuntimeScheduleCompiler(config.DatasourcesConfig{{Id: "feed"}}, sources, sources)
		scheduling := config.SchedulingConfig{BoardOverrides: []config.BoardOverrideConfig{{
			Board: "override", When: config.ConditionConfig{Datasource: "feed", Field: "away", Equals: json.RawMessage("true")},
		}}}
		plan, err := compiler.CompileRotation(scheduling, playlistBoardConfigs(boards), boards, alerts, false)
		if err != nil {
			t.Fatal(err)
		}
		playback, power, _ := startPlaybackTest(t, plan, NewAlertQueue(alerts, sources))
		if got := power.Status().Board; got != "override" {
			t.Fatalf("expected saved override, got %q", got)
		}
		index := 1
		pin := PlaybackRequest{Mode: PlaybackPin, Revision: playback.Status().Revision, Board: &index, DurationSeconds: 8}
		if err := playback.Set(pin, true); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := power.Status().Board; got != "pinned" {
			t.Fatalf("pin should take priority over the override, got %q", got)
		}
		if !alertSource.publish(testEvent(2*time.Second, time.Minute, `{}`)) {
			t.Fatal("alert was rejected")
		}
		synctest.Wait()
		if got := power.Status().Board; got != "alert" || playback.Status().Source != sourceAlert {
			t.Fatalf("alert should interrupt the pin, got %q", got)
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if got := power.Status().Board; got != "pinned" {
			t.Fatalf("expected pin to resume after alert, got %q", got)
		}
		if _, err := power.SetOverride(ForceAsleep, 3*time.Second); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if !power.Status().DisplayOff || playback.Status().Source != "asleep" || !errors.Is(playback.Set(pin, false), ErrPlaybackUnavailable) {
			t.Fatal("playback must respect display sleep")
		}
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if got := power.Status().Board; got != "pinned" || power.Status().DisplayOff {
			t.Fatalf("expected unexpired pin after wake, got %q", got)
		}
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if got := power.Status().Board; got != "override" || playback.Status().Mode != PlaybackAutomatic {
			t.Fatalf("expected pin to expire on wall-clock time, got %q", got)
		}
	})
}

func TestPlaybackPlanChangeKeepsNamedPinAndRejectsStalePositions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		boards := playbackTestBoards("first", "second")
		compiler := NewRuntimeScheduleCompiler(nil, nil, nil)
		compile := func(entries []plugins.BoardEntry) RotationPlan {
			t.Helper()
			plan, err := compiler.CompileRotation(config.SchedulingConfig{}, playlistBoardConfigs(entries), entries, nil, false)
			if err != nil {
				t.Fatal(err)
			}
			return plan
		}
		playback, power, plans := startPlaybackTest(t, compile(boards), nil)
		index := 0
		pin := PlaybackRequest{Mode: PlaybackPin, Revision: playback.Status().Revision, Board: &index}
		if err := playback.Set(pin, true); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		plans.Submit(SchedulePlan{Rotation: compile([]plugins.BoardEntry{boards[1], boards[0]})}, nil)
		synctest.Wait()
		view := playback.Status()
		if view.SelectedBoard == nil || *view.SelectedBoard != 1 || power.Status().Board != "first" {
			t.Fatalf("pin did not follow its stable board ID: %+v", view)
		}
		if !errors.Is(playback.Set(pin, true), ErrPlaybackConflict) {
			t.Fatal("stale board index was accepted")
		}
		plans.Submit(SchedulePlan{Rotation: compile(boards[1:])}, nil)
		synctest.Wait()
		if view := playback.Status(); view.Mode != PlaybackAutomatic || power.Status().Board != "second" {
			t.Fatalf("pin survived after its target was removed: %+v", view)
		}
	})
}

func TestPlaybackPlanChangeKeepsPinOnUnnamedBoard(t *testing.T) {
	playback := NewPlaybackController()
	boards := playbackTestBoards("first", "second")
	boards[0].Config.ID = ""
	boards[0].Instance = &plugins.BoardInstance{}
	boards[1].Instance = &plugins.BoardInstance{}
	playback.setPlan(boards, nil)
	index := 0
	if err := playback.Set(PlaybackRequest{Mode: PlaybackPin, Revision: playback.Status().Revision, Board: &index}, true); err != nil {
		t.Fatal(err)
	}
	playback.setPlan([]plugins.BoardEntry{boards[1], boards[0]}, nil)
	if got := playback.Status(); got.Mode != PlaybackPin || got.SelectedBoard == nil || *got.SelectedBoard != 1 {
		t.Fatalf("pin did not follow the unnamed board: %+v", got)
	}
}
