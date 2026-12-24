package plugins

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-plugin-library/types"
)

func TestRuntimeStatusShowsStartupTimeoutRecoveryAndDisabledBoardWithoutSettings(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ready := make(chan struct{})
		source := &lifecycleSource{ready: ready, stopped: make(chan struct{})}
		plugin := &fakeDatasourcePlugin{ds: map[string]types.DatasourceFactory{"source": func() types.Datasource { return source }}}
		cfg := &config.RootConfig{Datasources: config.DatasourcesConfig{{Id: "feed", Plugin: "p", DatasourceId: "source", Config: json.RawMessage(`{"token":"private-secret"}`)}}, Boards: config.BoardsConfig{{ID: "clock", Plugin: "p", BoardId: "clock", Config: json.RawMessage(`{"password":"private-secret"}`)}, {ID: "missing", Plugin: "p", BoardId: "missing"}}}
		status := NewRuntimeStatus(cfg)
		if status.Snapshot().Datasources[0].State != "waiting" {
			t.Fatal("initial wait not reported")
		}
		c := BeginDatasources(context.Background(), PluginData{ById: PluginMap{"p": plugin}}, cfg.Datasources, time.Now().Add(time.Second), time.Second, nil, nil, nil, status)
		c.WaitInitial()
		if got := status.Snapshot().Datasources[0]; got.State != "timed out" || got.Reason == "" {
			t.Fatalf("missing timeout: %+v", got)
		}
		close(ready)
		<-c.Recoveries()
		if got := status.Snapshot().Datasources[0]; got.State != "ready" {
			t.Fatalf("missing recovery: %+v", got)
		}
		board := BoardEntry{Instance: &BoardInstance{}, Board: &fakeBoard{}, Config: cfg.Boards[0]}
		snapshot := NewBoardSnapshot(cfg, []BoardEntry{board}, nil)
		status.SetBoards(snapshot)
		board.Health().Failed()
		board.Health().Failed()
		board.Health().Failed()
		got := status.Snapshot()
		if got.Boards[0].State != "disabled" || got.Boards[0].Failures != 3 || got.Boards[1].State != "unavailable" {
			t.Fatalf("bad board status: %+v", got.Boards)
		}
		encoded, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(encoded), "private-secret") || strings.Contains(string(encoded), "password") {
			t.Fatalf("leaked settings: %s", encoded)
		}
		c.Stop(context.Background())
	})
}
