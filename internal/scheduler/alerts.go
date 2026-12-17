package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/benwiebe/udb-core/internal/plugins"
	"github.com/benwiebe/udb-plugin-library/types"
)

const alertQueueCapacity = 32

type queuedAlert struct {
	event   types.AlertEvent
	targets []plugins.AlertBoardEntry
}

// AlertQueue receives events independently of display rendering. Its active
// lifetime is one awake rotation after startup.
type AlertQueue struct {
	mu      sync.Mutex
	active  context.Context
	power   *PowerSchedule
	routes  map[string]map[string][]plugins.AlertBoardEntry
	pending []queuedAlert
	ready   chan struct{}
}

// NewAlertQueue registers publishers before datasource Start is called.
func NewAlertQueue(boards []plugins.AlertBoardEntry, sources map[string]types.Datasource) *AlertQueue {
	if len(boards) == 0 {
		return nil
	}
	q := &AlertQueue{
		routes: make(map[string]map[string][]plugins.AlertBoardEntry),
		ready:  make(chan struct{}, 1),
	}
	for _, board := range boards {
		byType := q.routes[board.Config.Datasource]
		if byType == nil {
			byType = make(map[string][]plugins.AlertBoardEntry)
			q.routes[board.Config.Datasource] = byType
		}
		byType[board.EventType] = append(byType[board.EventType], board)
	}
	for id := range q.routes {
		sources[id].(types.AlertDatasource).SetAlertPublisher(func(event types.AlertEvent) bool {
			return q.publish(id, event)
		})
	}
	return q
}

// KeepStarted removes routes for datasources whose Start failed.
func (q *AlertQueue) KeepStarted(sources map[string]types.Datasource) *AlertQueue {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	for id := range q.routes {
		if sources[id] == nil {
			delete(q.routes, id)
		}
	}
	if len(q.routes) == 0 {
		return nil
	}
	return q
}

func (q *AlertQueue) open(ctx context.Context, power *PowerSchedule) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.active, q.power = ctx, power
}

func (q *AlertQueue) close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.active, q.power = nil, nil
	q.pending = nil
	select {
	case <-q.ready:
	default:
	}
}

// awake is called with mu held.
func (q *AlertQueue) awake(now time.Time) bool {
	return q.active != nil && q.active.Err() == nil && (q.power == nil || !q.power.isOff(now))
}

func (q *AlertQueue) publish(source string, event types.AlertEvent) bool {
	if event.Duration <= 0 || event.OccurredAt.IsZero() || !event.ExpiresAt.After(event.OccurredAt) ||
		(len(event.Payload) != 0 && !json.Valid(event.Payload)) {
		return false
	}
	q.mu.Lock()
	now := time.Now()
	targets := q.routes[source][event.Type]
	if len(targets) == 0 || !q.awake(now) || !now.Before(event.ExpiresAt) {
		q.mu.Unlock()
		return false
	}
	q.expire(now)
	if len(q.pending) == alertQueueCapacity {
		q.mu.Unlock()
		slog.Warn("alert queue full", "datasource", source, "type", event.Type)
		return false
	}
	event.Payload = bytes.Clone(event.Payload)
	q.pending = append(q.pending, queuedAlert{event, targets})
	select {
	case q.ready <- struct{}{}:
	default:
	}
	q.mu.Unlock()
	return true
}

// expire is called with mu held.
func (q *AlertQueue) expire(now time.Time) {
	q.pending = slices.DeleteFunc(q.pending, func(queued queuedAlert) bool {
		return !now.Before(queued.event.ExpiresAt)
	})
}

func (q *AlertQueue) hasPending(now time.Time) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.expire(now)
	return q.awake(now) && len(q.pending) > 0
}

func (q *AlertQueue) next() (queuedAlert, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := time.Now()
	q.expire(now)
	if !q.awake(now) || len(q.pending) == 0 {
		return queuedAlert{}, false
	}
	next := q.pending[0]
	q.pending = slices.Delete(q.pending, 0, 1)
	return next, true
}

func (r *boardRotation) runAlerts(ctx context.Context, power *PowerSchedule) bool {
	awake := func() bool {
		return ctx.Err() == nil && (power == nil || !power.isOff(time.Now()))
	}
	// Selection checks are suspended while an alert owns the display.
	selectionChecks, alertChecks, reloadChecks := r.selectionChecks, r.alertChecks, r.reloadChecks
	r.selectionChecks, r.alertChecks, r.reloadChecks, r.checkVisit = nil, nil, nil, awake
	defer func() {
		r.selectionChecks, r.alertChecks, r.reloadChecks, r.checkVisit = selectionChecks, alertChecks, reloadChecks, nil
	}()
	shown := false
	for queued, ok := r.alerts.next(); ok; queued, ok = r.alerts.next() {
		for _, target := range queued.targets {
			event := queued.event
			if !awake() || !time.Now().Before(event.ExpiresAt) {
				break
			}
			event.Payload = bytes.Clone(event.Payload)
			render, err := target.Board.PrepareAlert(event)
			if err != nil || render == nil {
				slog.Warn("could not prepare alert board", "board", target.Config.BoardID, "type", event.Type, "err", err)
				continue
			}
			if !awake() || !time.Now().Before(event.ExpiresAt) {
				break
			}
			duration := max(event.Duration, target.MinDuration)
			if target.MaxDuration > 0 {
				duration = min(duration, target.MaxDuration)
			}
			visit, cancel := context.WithCancel(ctx)
			r.runDynamic(visit, target.Config.BoardID, duration, nil, func(timing types.RenderContext) types.AnimationFrame {
				frame := render(timing)
				if frame.Img == nil || frame.Duration <= 0 {
					slog.Warn("invalid alert frame", "board", target.Config.BoardID, "type", event.Type)
					cancel()
				}
				return frame
			})
			cancel()
			shown = true
		}
		if r.reload.pending() {
			break
		}
	}
	return shown
}
