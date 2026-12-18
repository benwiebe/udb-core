package scheduler

import (
	"reflect"
	"slices"
	"sync/atomic"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/plugins"
)

// RotationPlan groups the selections that change together on a config reload.
type RotationPlan struct {
	playlists     *PlaylistSchedule
	overrides     *BoardOverrideSchedule
	config        config.SchedulingConfig
	boards        []plugins.BoardEntry
	alerts        []plugins.AlertBoardEntry
	managesBoards bool
}

func (p RotationPlan) Matches(scheduling config.SchedulingConfig) bool {
	return reflect.DeepEqual(p.config, scheduling)
}

func (p RotationPlan) equivalent(other RotationPlan) bool {
	return p.Matches(other.config) && p.managesBoards == other.managesBoards &&
		(!p.managesBoards || (slices.EqualFunc(p.boards, other.boards, sameBoard) &&
			slices.EqualFunc(p.alerts, other.alerts, sameAlertBinding)))
}

func sameBoard(a, b plugins.BoardEntry) bool {
	if a.Instance != nil || b.Instance != nil {
		return a.Instance == b.Instance && a.Config.ID == b.Config.ID && a.Config.DurationSeconds == b.Config.DurationSeconds
	}
	return reflect.DeepEqual(a.Config, b.Config) && samePluginInstance(a.Board, b.Board)
}

// SchedulePlan applies rotation and power settings from the same config save.
type SchedulePlan struct {
	Rotation RotationPlan
	Power    *PowerSchedule
}

type scheduleUpdate struct {
	plan    SchedulePlan
	applied func()
}

// ScheduleUpdates holds the latest validated change. Submitting does not wait
// for a synchronous render or an active alert to finish.
type ScheduleUpdates struct {
	next    atomic.Pointer[scheduleUpdate]
	changed chan struct{}
}

func NewScheduleUpdates() *ScheduleUpdates {
	return &ScheduleUpdates{changed: make(chan struct{}, 1)}
}

// Submit replaces any plan the scheduler has yet to accept. Applied is called
// by the scheduler when it takes ownership of the plan.
func (u *ScheduleUpdates) Submit(plan SchedulePlan, applied func()) {
	u.next.Store(&scheduleUpdate{plan, applied})
	u.notify()
}

func (u *ScheduleUpdates) notify() {
	select {
	case u.changed <- struct{}{}:
	default:
	}
}

// rotationReload is owned by the display loop and survives off-hours.
type rotationReload struct {
	updates      *ScheduleUpdates
	current      *RotationPlan
	power        *PowerController
	alerts       *AlertQueue
	playback     *PlaybackController
	legacyBoards []plugins.BoardEntry
}

func (r *rotationReload) rotationPending() bool {
	if r == nil {
		return false
	}
	change := r.updates.next.Load()
	return change != nil && (r.current == nil || !r.current.equivalent(change.plan.Rotation))
}

func (r *rotationReload) notifications() <-chan struct{} {
	if r == nil {
		return nil
	}
	return r.updates.changed
}

func (r *rotationReload) accept() {
	if r != nil {
		if change := r.updates.next.Swap(nil); change != nil {
			r.apply(change)
		}
	}
}

// A power-only edit can apply while the current board or alert holds its slot.
func (r *rotationReload) acceptPowerOnly() bool {
	if r == nil || r.current == nil {
		return false
	}
	change := r.updates.next.Load()
	if change == nil || !r.current.equivalent(change.plan.Rotation) ||
		!r.updates.next.CompareAndSwap(change, nil) {
		return false
	}
	r.apply(change)
	return true
}

func (r *rotationReload) apply(change *scheduleUpdate) {
	if change.plan.Power != nil {
		r.power.setSchedule(change.plan.Power)
	}
	plan := &change.plan.Rotation
	if r.current == nil || !r.current.equivalent(*plan) {
		routesChanged := r.current == nil || !r.current.managesBoards ||
			!slices.EqualFunc(r.current.alerts, plan.alerts, sameAlertBinding)
		r.current = plan
		if plan.managesBoards {
			r.legacyBoards = nil
		}
		if r.alerts != nil && plan.managesBoards && routesChanged {
			r.alerts.replaceRoutes(plan.alerts)
		}
		r.refreshPlaybackCatalog()
	}
	if change.applied != nil {
		change.applied()
	}
}

func (r *rotationReload) refreshPlaybackCatalog() {
	if r.playback == nil {
		return
	}
	boards := r.legacyBoards
	if r.current.managesBoards {
		boards = r.current.boards
	}
	r.playback.setPlan(boards, r.current.playlists)
}
