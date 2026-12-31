package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"reflect"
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
	power   *PowerController
	routes  map[string]map[string][]plugins.AlertBoardEntry
	pending []queuedAlert
	ready   chan struct{}
}

// NewAlertQueue registers publishers before datasource Start is called.
func NewAlertQueue(boards []plugins.AlertBoardEntry, sources map[string]types.Datasource) *AlertQueue {
	q := &AlertQueue{ready: make(chan struct{}, 1)}
	q.replaceRoutes(boards)
	for id, source := range sources {
		q.RegisterDatasource(id, source)
	}
	return q
}

// RegisterDatasource installs a publisher after Init and before Start.
func (q *AlertQueue) RegisterDatasource(id string, source types.Datasource) {
	if publisher, ok := source.(types.AlertDatasource); ok {
		publisher.SetAlertPublisher(func(event types.AlertEvent) bool {
			return q.publish(id, event)
		})
	}
}

// SetStartupRoutes installs routes prepared before the display loop starts.
func (q *AlertQueue) SetStartupRoutes(boards []plugins.AlertBoardEntry) {
	q.replaceRoutes(boards)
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
	return q
}

func (q *AlertQueue) HasRoutes() bool {
	if q == nil {
		return false
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.routes) > 0
}

func sameAlertBinding(a, b plugins.AlertBoardEntry) bool {
	if a.EventType != b.EventType || a.MinDuration != b.MinDuration || a.MaxDuration != b.MaxDuration ||
		a.Config.Datasource != b.Config.Datasource {
		return false
	}
	if a.Binding != nil || b.Binding != nil {
		return a.Binding == b.Binding
	}
	return reflect.DeepEqual(a.Config, b.Config) && samePluginInstance(a.Board, b.Board)
}

// samePluginInstance avoids inspecting mutable fields in running plugins.
func samePluginInstance(a, b any) bool {
	typeA := reflect.TypeOf(a)
	return typeA == reflect.TypeOf(b) && (typeA == nil || (reflect.ValueOf(a).Comparable() && reflect.ValueOf(b).Comparable() && a == b))
}

func (q *AlertQueue) replaceRoutes(boards []plugins.AlertBoardEntry) {
	routes := make(map[string]map[string][]plugins.AlertBoardEntry)
	for _, board := range boards {
		byType := routes[board.Config.Datasource]
		if byType == nil {
			byType = make(map[string][]plugins.AlertBoardEntry)
			routes[board.Config.Datasource] = byType
		}
		byType[board.EventType] = append(byType[board.EventType], board)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.routes = routes
	for i := range q.pending {
		pending := &q.pending[i]
		var retained []plugins.AlertBoardEntry
		for _, target := range pending.targets {
			next := routes[target.Config.Datasource][pending.event.Type]
			if slices.ContainsFunc(next, func(candidate plugins.AlertBoardEntry) bool {
				return sameAlertBinding(target, candidate)
			}) {
				retained = append(retained, target)
			}
		}
		pending.targets = retained
	}
	q.pending = slices.DeleteFunc(q.pending, func(pending queuedAlert) bool {
		return len(pending.targets) == 0
	})
}

func (q *AlertQueue) open(ctx context.Context, power *PowerController) {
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
	return q.active != nil && q.active.Err() == nil && !q.power.isOff(now)
}

func (q *AlertQueue) publish(source string, event types.AlertEvent) bool {
	if event.Duration <= 0 || event.OccurredAt.IsZero() || !event.ExpiresAt.After(event.OccurredAt) ||
		(len(event.Payload) != 0 && !json.Valid(event.Payload)) {
		return false
	}
	q.mu.Lock()
	now := time.Now()
	targets := q.routes[source][event.Type]
	if !hasLiveAlertTarget(targets) || !q.awake(now) || !now.Before(event.ExpiresAt) {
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
		return !now.Before(queued.event.ExpiresAt) || !hasLiveAlertTarget(queued.targets)
	})
}

func hasLiveAlertTarget(targets []plugins.AlertBoardEntry) bool {
	return slices.ContainsFunc(targets, func(target plugins.AlertBoardEntry) bool {
		return !target.Health().Disabled()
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

func (r *boardRotation) runAlerts(ctx context.Context) bool {
	awake := func() bool {
		return ctx.Err() == nil && !r.power.isOff(time.Now())
	}
	// Selection checks are suspended while an alert owns the display.
	selectionChecks, alertChecks := r.selectionChecks, r.alertChecks
	r.selectionChecks, r.alertChecks, r.checkVisit = nil, nil, awake
	defer func() {
		r.selectionChecks, r.alertChecks, r.checkVisit = selectionChecks, alertChecks, nil
	}()
	shown := false
	for !r.reload.rotationPending() {
		queued, ok := r.alerts.next()
		if !ok {
			break
		}
		for _, target := range queued.targets {
			if target.Health().Disabled() {
				continue
			}
			event := queued.event
			if !awake() || !time.Now().Before(event.ExpiresAt) {
				break
			}
			event.Payload = bytes.Clone(event.Payload)
			preparation, cancelPreparation := context.WithDeadline(ctx, event.ExpiresAt)
			render, err := target.Board.PrepareAlert(preparation, event)
			cancelPreparation()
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
			deadline := time.Now().Add(duration)
			visit, cancel := context.WithDeadline(ctx, deadline)
			valid, displayFailure, renderErr := r.runDynamic(visit, target.Config.BoardID, duration, nil, target.Transform, render)
			outcome, visitErr := finishVisit(ctx, visit, deadline, valid, displayFailure, renderErr)
			recordBoardVisit(target.Health(), target.Config.BoardID, outcome, visitErr)
			cancel()
			shown = true
		}
	}
	return shown
}
