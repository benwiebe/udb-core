package scheduler

import (
	"context"
	"time"

	"github.com/benwiebe/udb-plugin-library/types"
)

const datasourceWakeLead = 5 * time.Minute

// datasourceSleeping is true only when the entire wake lead remains off.
// Walk actual clock transitions to handle daylight saving gaps and repeats.
func (s powerState) datasourceSleeping(now time.Time) bool {
	if !s.isOff(now) {
		return false
	}
	end := now.Add(datasourceWakeLead)
	for now.Before(end) {
		next := s.nextCheck(now)
		if next.IsZero() || next.After(end) {
			next = end
		}
		if !s.isOff(next) {
			return false
		}
		now = next
	}
	return true
}

// StartDatasourcePower notifies optional sleep-aware sources before Start and
// follows the schedule independently of board rendering and initialization.
func StartDatasourcePower(ctx context.Context, power *PowerController, sources map[string]types.Datasource) <-chan struct{} {
	done := make(chan struct{})
	if power == nil || ctx.Err() != nil {
		close(done)
		return done
	}
	var aware []types.SleepAwareDatasource
	for _, source := range sources {
		if source, ok := source.(types.SleepAwareDatasource); ok {
			aware = append(aware, source)
		}
	}
	if len(aware) == 0 {
		close(done)
		return done
	}
	set := func(sleeping bool) {
		for _, source := range aware {
			source.SetSleeping(sleeping)
		}
	}
	state, _ := power.snapshot()
	sleeping := state.datasourceSleeping(time.Now())
	if state.schedule.HasOffHours() || sleeping {
		set(sleeping)
	}
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			state, changed := power.snapshot()
			now := time.Now()
			next := state.datasourceSleeping(now)
			if next != sleeping {
				set(next)
				sleeping = next
			}
			check := state.nextCheck(now)
			lead := state.until.Add(-datasourceWakeLead)
			if state.override == ForceAsleep && now.Before(lead) && (check.IsZero() || lead.Before(check)) {
				check = lead
			}
			select {
			case <-ctx.Done():
			case <-changed:
			case <-powerTimer(check):
			}
		}
	}()
	return done
}
