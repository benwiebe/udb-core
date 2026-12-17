package scheduler

import "sync/atomic"

// RotationPlan groups the selections that change together on a config reload.
type RotationPlan struct {
	playlists *PlaylistSchedule
	overrides *BoardOverrideSchedule
}

type rotationUpdate struct {
	plan    RotationPlan
	applied func()
}

// RotationUpdates holds the latest validated change. Submitting does not wait
// for a synchronous render or an active alert to finish.
type RotationUpdates struct {
	next    atomic.Pointer[rotationUpdate]
	changed chan struct{}
}

func NewRotationUpdates() *RotationUpdates {
	return &RotationUpdates{changed: make(chan struct{}, 1)}
}

// Submit replaces any plan the scheduler has yet to accept. Applied is called
// by the scheduler when it takes ownership of the plan.
func (u *RotationUpdates) Submit(plan RotationPlan, applied func()) {
	u.next.Store(&rotationUpdate{plan, applied})
	select {
	case u.changed <- struct{}{}:
	default:
	}
}

// rotationReload is owned by the display loop and survives off-hours.
type rotationReload struct {
	updates *RotationUpdates
	current *RotationPlan
}

func (r *rotationReload) pending() bool {
	return r != nil && r.updates.next.Load() != nil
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
			r.current = &change.plan
			if change.applied != nil {
				change.applied()
			}
		}
	}
}
