package scheduler

import (
	"context"
	"reflect"
	"slices"
	"sync"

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
	// Datasource IDs identify fixed instances for the lifetime of Core. The
	// order is the slot assigned to each provider in the compiled conditions.
	providerIDs []string
}

func (p RotationPlan) Matches(scheduling config.SchedulingConfig) bool {
	return reflect.DeepEqual(p.config, scheduling)
}

func (p RotationPlan) equivalent(other RotationPlan) bool {
	return p.Matches(other.config) && p.managesBoards == other.managesBoards &&
		slices.Equal(p.providerIDs, other.providerIDs) &&
		(!p.managesBoards || (slices.EqualFunc(p.boards, other.boards, sameBoard) &&
			slices.EqualFunc(p.alerts, other.alerts, sameAlertBinding)))
}

func sameBoard(a, b plugins.BoardEntry) bool {
	if a.Instance != nil || b.Instance != nil {
		return a.Instance == b.Instance && a.Config.ID == b.Config.ID && a.Config.EffectiveDurationSeconds() == b.Config.EffectiveDurationSeconds()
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
	mu      sync.Mutex
	next    *scheduleUpdate
	current *RotationPlan
	owner   boardOwnership
	cleanup boardCleanup
	closed  bool
	changed chan struct{}
}

func NewScheduleUpdates() *ScheduleUpdates {
	u := &ScheduleUpdates{changed: make(chan struct{}, 1)}
	u.owner.cleanup = &u.cleanup
	return u
}

// SetInitial establishes ownership before editors can submit replacement plans.
func (u *ScheduleUpdates) SetInitial(plan RotationPlan) {
	if u == nil {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed || u.current != nil {
		return
	}
	copy := plan
	u.current = &copy
	u.owner.retain(plan)
}

// Submit replaces any plan the scheduler has yet to accept.
func (u *ScheduleUpdates) Submit(plan SchedulePlan, applied func()) {
	u.mu.Lock()
	if u.closed {
		u.mu.Unlock()
		return
	}
	u.owner.retain(plan.Rotation)
	old := u.next
	u.next = &scheduleUpdate{plan, applied}
	if old != nil {
		u.owner.release(old.plan.Rotation)
	}
	u.mu.Unlock()
	u.notify()
}

func (u *ScheduleUpdates) notify() {
	select {
	case u.changed <- struct{}{}:
	default:
	}
}

func (u *ScheduleUpdates) pending() *scheduleUpdate { u.mu.Lock(); defer u.mu.Unlock(); return u.next }
func (u *ScheduleUpdates) take(equivalent *RotationPlan) *scheduleUpdate {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.next == nil || (equivalent != nil && !equivalent.equivalent(u.next.plan.Rotation)) {
		return nil
	}
	next := u.next
	u.next = nil
	return next
}
func (u *ScheduleUpdates) activate(plan RotationPlan) {
	u.mu.Lock()
	defer u.mu.Unlock()
	old := u.current
	copy := plan
	u.current = &copy
	if old != nil {
		u.owner.release(*old)
	}
}

// Close retires all owned instances and waits for cleanup within ctx's budget.
// Call after the display loop and producers have stopped.
func (u *ScheduleUpdates) Close(ctx context.Context) {
	if u == nil {
		return
	}
	u.mu.Lock()
	if !u.closed {
		u.closed = true
		if u.next != nil {
			u.owner.release(u.next.plan.Rotation)
			u.next = nil
		}
		if u.current != nil {
			u.owner.release(*u.current)
			u.current = nil
		}
	}
	u.mu.Unlock()
	u.cleanup.wait(ctx)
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
	change := r.updates.pending()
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
		if change := r.updates.take(nil); change != nil {
			r.apply(change)
			r.updates.activate(change.plan.Rotation)
		}
	}
}

// A power-only edit can apply while the current board or alert holds its slot.
func (r *rotationReload) acceptPowerOnly() bool {
	if r == nil || r.current == nil {
		return false
	}
	change := r.updates.take(r.current)
	if change == nil {
		return false
	}
	r.apply(change)
	r.updates.activate(change.plan.Rotation)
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
