package scheduler

import (
	"errors"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/benwiebe/udb-core/internal/plugins"
)

type PlaybackMode string

const (
	PlaybackAutomatic PlaybackMode = "automatic"
	PlaybackPlaylist  PlaybackMode = "playlist"
	PlaybackPin       PlaybackMode = "pin"
	PlaybackJump      PlaybackMode = "jump"
)

var (
	ErrPlaybackUnavailable = errors.New("playback controls are waiting for the display")
	ErrPlaybackConflict    = errors.New("playback options changed; select again")
	ErrPlaybackInvalid     = errors.New("invalid playback request")
)

type PlaybackRequest struct {
	Mode            PlaybackMode `json:"mode"`
	Revision        uint64       `json:"revision"`
	Playlist        string       `json:"playlist,omitempty"`
	Board           *int         `json:"board,omitempty"`
	Visit           *int         `json:"visit,omitempty"`
	DurationSeconds int64        `json:"durationSeconds,omitempty"`
}

type PlaybackBoard struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
}

type PlaybackPlaylistOption struct {
	ID       string `json:"id"`
	Eligible bool   `json:"eligible"`
}

type PlaybackVisit struct {
	PlaybackBoard
	Eligible bool `json:"eligible"`
}

// PlaybackStatus combines the requested mode and the scheduler's latest selection.
// Board and visit indices refer to the lists published with this revision.
type PlaybackStatus struct {
	Revision       uint64                   `json:"revision"`
	Mode           PlaybackMode             `json:"mode"`
	SelectedBoard  *int                     `json:"selectedBoard,omitempty"`
	SelectedList   string                   `json:"selectedPlaylist,omitempty"`
	Until          time.Time                `json:"until,omitzero"`
	Source         string                   `json:"source"`
	ActivePlaylist *string                  `json:"activePlaylist,omitempty"`
	CurrentVisit   *int                     `json:"currentVisit,omitempty"`
	JumpPending    bool                     `json:"jumpPending"`
	Notice         string                   `json:"notice,omitempty"`
	Boards         []PlaybackBoard          `json:"boards"`
	Playlists      []PlaybackPlaylistOption `json:"playlists"`
	Visits         []PlaybackVisit          `json:"visits"`
}

type playbackIntent struct {
	mode     PlaybackMode
	board    int
	playlist string
	until    time.Time
	jump     *playbackJump
}

type playbackJump struct {
	playlist string
	visit    int
}

// PlaybackController keeps temporary requests in memory and wakes the display
// loop to evaluate them. The display loop publishes options from its own plan.
type PlaybackController struct {
	mu      sync.Mutex
	changed chan struct{}
	intent  playbackIntent
	view    PlaybackStatus
	boards  []plugins.BoardEntry
}

func NewPlaybackController() *PlaybackController {
	return &PlaybackController{changed: make(chan struct{}, 1), view: PlaybackStatus{Source: "waiting"}}
}

func (p *PlaybackController) Status() PlaybackStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	intent := p.intent
	if !intent.until.IsZero() && !time.Now().Before(intent.until) {
		intent = playbackIntent{}
	}
	status := p.view
	status.Mode = PlaybackAutomatic
	if intent.mode != "" {
		status.Mode = intent.mode
	}
	if intent.mode == PlaybackPin {
		status.SelectedBoard = &intent.board
	}
	status.SelectedList, status.Until, status.JumpPending = intent.playlist, intent.until, intent.jump != nil
	return status
}

func (p *PlaybackController) Set(req PlaybackRequest, awake bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	if !p.intent.until.IsZero() && !now.Before(p.intent.until) {
		p.intent = playbackIntent{}
	}
	if req.Mode == PlaybackAutomatic {
		p.intent = playbackIntent{}
		p.view.Notice = ""
		p.notify()
		return nil
	}
	if req.Mode != PlaybackPin && req.Mode != PlaybackPlaylist && req.Mode != PlaybackJump {
		return ErrPlaybackInvalid
	}
	if !awake || p.view.Revision == 0 || p.view.Source == "asleep" {
		return ErrPlaybackUnavailable
	}
	if req.Revision != p.view.Revision {
		return ErrPlaybackConflict
	}
	if req.DurationSeconds < 0 || req.DurationSeconds > math.MaxInt64/int64(time.Second) {
		return ErrPlaybackInvalid
	}
	var until time.Time
	if req.DurationSeconds > 0 {
		until = now.Add(time.Duration(req.DurationSeconds) * time.Second)
	}
	switch req.Mode {
	case PlaybackPlaylist:
		if until.IsZero() {
			return ErrPlaybackInvalid
		}
		if !slices.ContainsFunc(p.view.Playlists, func(option PlaybackPlaylistOption) bool {
			return option.ID == req.Playlist && option.Eligible
		}) {
			return ErrPlaybackConflict
		}
		p.intent = playbackIntent{mode: PlaybackPlaylist, playlist: req.Playlist, until: until}
	case PlaybackPin:
		if req.Board == nil || *req.Board < 0 || *req.Board >= len(p.view.Boards) {
			return ErrPlaybackInvalid
		}
		p.intent = playbackIntent{mode: PlaybackPin, board: *req.Board, until: until}
	case PlaybackJump:
		if !until.IsZero() || req.Visit == nil || *req.Visit < 0 {
			return ErrPlaybackInvalid
		}
		if p.intent.mode == PlaybackPin || p.view.Source != sourcePlaylist || p.view.ActivePlaylist == nil ||
			*p.view.ActivePlaylist != req.Playlist || *req.Visit >= len(p.view.Visits) || !p.view.Visits[*req.Visit].Eligible {
			return ErrPlaybackConflict
		}
		p.intent.jump = &playbackJump{req.Playlist, *req.Visit}
	}
	p.view.Notice = ""
	p.notify()
	return nil
}

func (p *PlaybackController) notify() {
	select {
	case p.changed <- struct{}{}:
	default:
	}
}

func (p *PlaybackController) releaseFailedPin() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.intent.mode == PlaybackPin {
		p.intent = playbackIntent{}
		p.view.Notice = "The pinned board failed; automatic playback resumed."
		p.notify()
	}
}

func (p *PlaybackController) current(now time.Time) playbackIntent {
	if p == nil {
		return playbackIntent{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.intent.until.IsZero() && !now.Before(p.intent.until) {
		p.intent = playbackIntent{}
	}
	return p.intent
}

func (p *PlaybackController) setPlan(boards []plugins.BoardEntry, playlists *PlaylistSchedule) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.view.Revision++
	p.view.Notice = ""
	p.view.ActivePlaylist, p.view.CurrentVisit, p.view.Visits = nil, nil, nil
	p.view.Source = "waiting"
	if p.intent.jump != nil {
		p.view.Notice = "The rotation changed before the jump could apply."
		p.intent.jump = nil
	}
	options := make([]PlaybackBoard, len(boards))
	for i, entry := range boards {
		options[i] = playbackBoard(entry)
	}
	switch p.intent.mode {
	case PlaybackPin:
		index := -1
		if p.intent.board >= 0 && p.intent.board < len(p.boards) {
			old := p.boards[p.intent.board]
			index = slices.IndexFunc(boards, func(next plugins.BoardEntry) bool {
				if old.Config.ID == "" || old.Config.ID != next.Config.ID {
					return false
				}
				if old.Instance != nil || next.Instance != nil {
					return old.Instance == next.Instance
				}
				return samePluginInstance(old.Board, next.Board)
			})
		}
		if index < 0 {
			p.intent = playbackIntent{}
		} else {
			p.intent.board = index
		}
	case PlaybackPlaylist:
		if playlists == nil || playlists.byID[p.intent.playlist] == nil {
			p.intent = playbackIntent{}
		}
	}
	p.view.Boards = options
	p.boards = slices.Clone(boards)
	p.view.Playlists = nil
}

func playbackBoard(entry plugins.BoardEntry) PlaybackBoard {
	name := entry.Name
	if name == "" {
		name = entry.Config.BoardId
	}
	return PlaybackBoard{ID: entry.Config.ID, Name: name}
}

const (
	sourcePlaylist = "playlist"
	sourceOverride = "override"
	sourcePin      = "pin"
	sourceAlert    = "alert"
	sourceIdle     = "idle"
)

func (p *PlaybackController) recordSelection(source string, index int) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.view.Source = source
	p.view.CurrentVisit = nil
	if source == sourcePlaylist {
		p.view.CurrentVisit = &index
	}
}

func (p *PlaybackController) recordOptions(active *playlist, playlists *PlaylistSchedule, evaluatedAt time.Time, facts []datasourceFacts) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.view.Playlists = nil
	if playlists != nil {
		options := make([]PlaybackPlaylistOption, 0, len(playlists.ordered))
		for _, list := range playlists.ordered {
			options = append(options, PlaybackPlaylistOption{list.id, list.eligible(evaluatedAt, facts)})
		}
		p.view.Playlists = options
	}
	p.view.ActivePlaylist, p.view.Visits = nil, nil
	if active == nil || len(active.boards) == 0 {
		return
	}
	p.view.ActivePlaylist = &active.id
	visits := make([]PlaybackVisit, len(active.boards))
	for i, entry := range active.boards {
		visits[i] = PlaybackVisit{playbackBoard(entry), active.entryEligible(i, evaluatedAt, facts)}
	}
	p.view.Visits = visits
}

func (p *PlaybackController) takeJump(jump *playbackJump, available bool) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.intent.jump != jump {
		return false
	}
	p.intent.jump = nil
	if !available {
		p.view.Notice = "The selected playlist visit is no longer available."
	}
	return available
}

func (p *PlaybackController) sleep() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.intent.jump = nil
	p.view.Source = "asleep"
	p.view.ActivePlaylist, p.view.CurrentVisit, p.view.Visits = nil, nil, nil
}
