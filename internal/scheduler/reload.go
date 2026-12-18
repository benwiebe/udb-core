package scheduler

import (
	"reflect"
	"sync/atomic"

	"github.com/benwiebe/udb-core/internal/config"
)

// RotationPlan groups the selections that change together on a config reload.
type RotationPlan struct {
	playlists *PlaylistSchedule
	overrides *BoardOverrideSchedule
	config    config.SchedulingConfig
}

func (p RotationPlan) Matches(scheduling config.SchedulingConfig) bool {
	return reflect.DeepEqual(p.config, scheduling)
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
	select {
	case u.changed <- struct{}{}:
	default:
	}
}

// rotationReload is owned by the display loop and survives off-hours.
type rotationReload struct {
	updates *ScheduleUpdates
	current *RotationPlan
	power   *PowerController
}

func (r *rotationReload) rotationPending() bool {
	if r == nil {
		return false
	}
	change := r.updates.next.Load()
	return change != nil && (r.current == nil || !r.current.Matches(change.plan.Rotation.config))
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
	if change == nil || !r.current.Matches(change.plan.Rotation.config) ||
		!r.updates.next.CompareAndSwap(change, nil) {
		return false
	}
	r.apply(change)
	return true
}

func (r *rotationReload) apply(change *scheduleUpdate) {
	r.current = &change.plan.Rotation
	if change.plan.Power != nil {
		r.power.setSchedule(change.plan.Power)
	}
	if change.applied != nil {
		change.applied()
	}
}
