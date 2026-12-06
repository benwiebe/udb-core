package scheduler

import (
	"context"
	"time"

	"github.com/benwiebe/udb-plugin-library/types"
)

const datasourceWakeLead = 5 * time.Minute

// datasourceSleeping is true only when the entire wake lead remains off.
// Walk actual clock transitions to handle daylight saving gaps and repeats.
func (s *PowerSchedule) datasourceSleeping(now time.Time) bool {
	if s == nil || !s.HasOffHours() || !s.isOff(now) {
		return false
	}
	end := now.Add(datasourceWakeLead)
	for now.Before(end) {
		next := now.Add(untilNextScheduleCheck(now.In(s.location)))
		if next.After(end) {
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
func StartDatasourcePower(ctx context.Context, schedule *PowerSchedule, sources map[string]types.Datasource) {
	if schedule == nil || !schedule.HasOffHours() || ctx.Err() != nil {
		return
	}
	var aware []types.SleepAwareDatasource
	for _, source := range sources {
		if source, ok := source.(types.SleepAwareDatasource); ok {
			aware = append(aware, source)
		}
	}
	if len(aware) == 0 {
		return
	}
	set := func(sleeping bool) {
		for _, source := range aware {
			source.SetSleeping(sleeping)
		}
	}
	sleeping := schedule.datasourceSleeping(time.Now())
	set(sleeping)
	go func() {
		for ctx.Err() == nil {
			wait(ctx, untilNextScheduleCheck(time.Now().In(schedule.location)))
			if ctx.Err() != nil {
				return
			}
			next := schedule.datasourceSleeping(time.Now())
			if next != sleeping {
				set(next)
				sleeping = next
			}
		}
	}()
}
