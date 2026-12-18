package scheduler

import (
	"context"
	"errors"
	"sync"
	"time"
)

// PowerOverride controls the current power state until the next scheduled
// sleep/wake boundary or an earlier requested deadline.
type PowerOverride uint8

const (
	FollowSchedule PowerOverride = iota
	ForceAwake
	ForceAsleep
)

var ErrNoPowerTransition = errors.New("power override needs a duration when there is no scheduled transition")

type powerState struct {
	schedule *PowerSchedule
	override PowerOverride
	until    time.Time
}

// PowerController shares the effective power policy with the display loop,
// alert admission, and sleep-aware datasources.
type PowerController struct {
	mu               sync.Mutex
	state            powerState
	changed          chan struct{}
	displayOff       bool
	transitionFailed bool
	failedTargetOff  bool
	board            string
}

// PowerStatus distinguishes what the schedule requests, what Core wants, and
// what the worker has successfully applied.
type PowerStatus struct {
	DisplayOff       bool
	DesiredOff       bool
	ScheduledOff     bool
	TransitionFailed bool
	Board            string
	OverrideUntil    time.Time
	NextTransition   time.Time
}

func NewPowerController(schedule *PowerSchedule) *PowerController {
	return &PowerController{state: powerState{schedule: schedule}, changed: make(chan struct{})}
}

// SetOverride changes the runtime policy and returns the expiry. Zero duration
// uses the next scheduled transition and requires one to exist. FollowSchedule
// clears the override and returns a zero expiry.
func (p *PowerController) SetOverride(mode PowerOverride, duration time.Duration) (time.Time, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if mode == FollowSchedule {
		p.state.override, p.state.until = FollowSchedule, time.Time{}
		p.notify()
		return time.Time{}, nil
	}
	if (mode != ForceAwake && mode != ForceAsleep) || duration < 0 {
		return time.Time{}, errors.New("invalid power override")
	}
	now := time.Now()
	var deadline time.Time
	if duration > 0 {
		deadline = now.Add(duration)
	}
	until := p.state.schedule.nextTransition(now, deadline)
	if until.IsZero() {
		return time.Time{}, ErrNoPowerTransition
	}
	p.state.override, p.state.until = mode, until
	p.notify()
	return until, nil
}

func (p *PowerController) Status() PowerStatus {
	now := time.Now()
	p.mu.Lock()
	state := p.state
	status := PowerStatus{
		DisplayOff: p.displayOff, DesiredOff: state.isOff(now), ScheduledOff: state.schedule.isOff(now), Board: p.board,
	}
	status.TransitionFailed = status.DisplayOff != status.DesiredOff && p.transitionFailed && p.failedTargetOff == status.DesiredOff
	p.mu.Unlock()
	if now.Before(state.until) {
		status.OverrideUntil = state.until
	}
	status.NextTransition = state.schedule.nextTransition(now, time.Time{})
	return status
}

func (p *PowerController) recordTransition(off bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.transitionFailed, p.failedTargetOff = err != nil, off
	if err == nil {
		p.displayOff, p.board = off, ""
	}
}

func (p *PowerController) recordBoard(board string) {
	if p != nil {
		p.mu.Lock()
		p.board = board
		p.mu.Unlock()
	}
}

func (p *PowerController) snapshot() (powerState, <-chan struct{}) {
	if p == nil {
		return powerState{}, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state.override != FollowSchedule && !time.Now().Before(p.state.until) {
		p.state.override, p.state.until = FollowSchedule, time.Time{}
	}
	return p.state, p.changed
}

func (p *PowerController) setSchedule(schedule *PowerSchedule) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.state.schedule.sameOffHours(schedule) {
		p.state.override, p.state.until = FollowSchedule, time.Time{}
	}
	p.state.schedule = schedule
	p.notify()
}

// notify is called with mu held. Each reader can wait for the next change.
func (p *PowerController) notify() {
	close(p.changed)
	p.changed = make(chan struct{})
}

func (p *PowerController) isOff(now time.Time) bool {
	state, _ := p.snapshot()
	return state.isOff(now)
}

func (s powerState) isOff(now time.Time) bool {
	if s.override != FollowSchedule && now.Before(s.until) {
		return s.override == ForceAsleep
	}
	return s.schedule.isOff(now)
}

func (s powerState) nextCheck(now time.Time) time.Time {
	var next time.Time
	if s.schedule.HasOffHours() {
		next = now.Add(untilNextScheduleCheck(now.In(s.schedule.location)))
	}
	if now.Before(s.until) && (next.IsZero() || s.until.Before(next)) {
		next = s.until
	}
	return next
}

func (p *PowerController) waitForChange(ctx context.Context, off bool, reload *rotationReload) {
	for ctx.Err() == nil {
		now := time.Now()
		state, changed := p.snapshot()
		if state.isOff(now) != off {
			return
		}
		select {
		case <-ctx.Done():
		case <-changed:
		case <-powerTimer(state.nextCheck(now)):
		case <-reload.notifications():
			return
		}
	}
}

func powerTimer(at time.Time) <-chan time.Time {
	if at.IsZero() {
		return nil
	}
	return time.After(time.Until(at))
}
