package plugins

import (
	"sync"

	"github.com/benwiebe/udb-core/internal/config"
)

type DatasourceStartupStatus struct {
	ID     string `json:"id"`
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}
type BoardStatus struct {
	ID       string `json:"id,omitempty"`
	Plugin   string `json:"plugin"`
	BoardID  string `json:"boardId"`
	Kind     string `json:"kind"`
	State    string `json:"state"`
	Reason   string `json:"reason,omitempty"`
	Failures int    `json:"failures,omitempty"`
}
type RuntimeSnapshot struct {
	Datasources []DatasourceStartupStatus `json:"datasources"`
	Boards      []BoardStatus             `json:"boards"`
}
type boardStatusEntry struct {
	status     BoardStatus
	health     *BoardHealth
	datasource string
}

// RuntimeStatus contains only identifiers and lifecycle state, never settings.
// Datasource readiness describes initial readiness, not ongoing health.
type RuntimeStatus struct {
	mu      sync.Mutex
	sources []DatasourceStartupStatus
	boards  []boardStatusEntry
}

func NewRuntimeStatus(cfg *config.RootConfig) *RuntimeStatus {
	status := &RuntimeStatus{}
	for _, source := range cfg.Datasources {
		status.sources = append(status.sources, DatasourceStartupStatus{ID: source.Id, State: "waiting", Reason: "Waiting for initial datasource readiness."})
	}
	for _, board := range cfg.Boards {
		status.boards = append(status.boards, boardStatusEntry{status: BoardStatus{ID: board.ID, Plugin: board.Plugin, BoardID: board.BoardId, Kind: "regular", State: "waiting", Reason: "Waiting for startup preparation."}})
	}
	for _, board := range cfg.AlertBoards {
		status.boards = append(status.boards, boardStatusEntry{status: BoardStatus{Plugin: board.Plugin, BoardID: board.BoardID, Kind: "alert", State: "waiting", Reason: "Waiting for startup preparation."}})
	}
	return status
}

func (s *RuntimeStatus) source(id, state, reason string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.sources {
		if s.sources[i].ID == id {
			s.sources[i].State = state
			s.sources[i].Reason = reason
		}
	}
}

// SetBoards records a scheduler-acknowledged snapshot, including unavailable rows.
func (s *RuntimeStatus) SetBoards(snapshot BoardSnapshot) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	boards := make([]boardStatusEntry, 0, len(snapshot.regular)+len(snapshot.alerts))
	for _, entry := range snapshot.regular {
		row := BoardStatus{ID: entry.Config.ID, Plugin: entry.Config.Plugin, BoardID: entry.Config.BoardId, Kind: "regular", State: "ready"}
		if entry.Board == nil {
			row.State = "unavailable"
			row.Reason = "Board could not initialize or its datasource is unavailable; check the UDB log."
		}
		boards = append(boards, boardStatusEntry{status: row, health: entry.Health(), datasource: entry.Config.Datasource})
	}
	for _, entry := range snapshot.alerts {
		row := BoardStatus{Plugin: entry.Config.Plugin, BoardID: entry.Config.BoardID, Kind: "alert", State: "ready"}
		if entry.Board == nil {
			row.State = "unavailable"
			row.Reason = "Alert board could not initialize or its datasource is unavailable; check the UDB log."
		}
		boards = append(boards, boardStatusEntry{status: row, health: entry.Health(), datasource: entry.Config.Datasource})
	}
	s.boards = boards
}

func (s *RuntimeStatus) Snapshot() RuntimeSnapshot {
	if s == nil {
		return RuntimeSnapshot{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := RuntimeSnapshot{Datasources: append([]DatasourceStartupStatus{}, s.sources...), Boards: make([]BoardStatus, 0, len(s.boards))}
	for _, entry := range s.boards {
		row := entry.status
		if row.State == "unavailable" && entry.datasource != "" {
			found := false
			for _, source := range s.sources {
				if source.ID != entry.datasource {
					continue
				}
				found = true
				if source.State != "ready" {
					row.Reason = "Selected datasource " + source.ID + " is " + source.State + ". " + source.Reason
				} else {
					row.Reason = "Board sizing, initialization, or datasource compatibility failed; check the UDB log."
				}
				break
			}
			if !found {
				row.Reason = "Selected datasource " + entry.datasource + " is not configured."
			}
		}
		if entry.health != nil {
			failures, rowDisabled, reason := entry.health.Status()
			row.Failures = failures
			if failures > 0 {
				row.Reason = reason
			}
			if rowDisabled {
				row.State = "disabled"
				row.Reason = reason + " Correct its settings and reinitialize it, or restart Core."
			}
		}
		out.Boards = append(out.Boards, row)
	}
	return out
}
