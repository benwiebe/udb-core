// Package benchmarkfixture supplies synthetic hockey events to manual benchmarks.
// It is linked only by the benchmark build overlay.
package benchmarkfixture

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	library "github.com/benwiebe/udb-plugin-library"
	"github.com/benwiebe/udb-plugin-library/types"
)

func init() { library.Register(&plugin{}) }

type plugin struct{}

func (*plugin) GetId() string                      { return "v1-benchmark" }
func (*plugin) GetName() string                    { return "V1 benchmark" }
func (*plugin) Configure(types.PluginConfig) error { return nil }
func (*plugin) GetDatasourceMap() map[string]types.DatasourceFactory {
	return map[string]types.DatasourceFactory{"hockey-events": func() types.Datasource { return &source{ready: make(chan struct{}), done: make(chan struct{})} }}
}

type source struct {
	ready, done chan struct{}
	cancel      context.CancelFunc
	publish     types.AlertPublisher
	once        sync.Once
	url         string
	client      *http.Client
}

func (*source) GetName() string              { return "Synthetic hockey events" }
func (*source) GetType() string              { return "v1-benchmark/hockey-events" }
func (*source) GetData() any                 { return nil }
func (*source) DataChanged() <-chan struct{} { return nil }
func (s *source) Ready() <-chan struct{}     { return s.ready }
func (*source) AlertTypes() []string {
	return []string{"benwiebe/plugin-hockey/goal", "benwiebe/plugin-hockey/penalty"}
}
func (s *source) SetAlertPublisher(p types.AlertPublisher) { s.publish = p }
func (s *source) Init(_ context.Context, raw json.RawMessage) error {
	var cfg struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return err
	}
	if cfg.URL != "http://127.0.0.1:18080/events" {
		return fmt.Errorf("benchmark event URL must be the loopback fixture")
	}
	s.url = cfg.URL
	return nil
}

type event struct {
	ID   int    `json:"id"`
	Kind string `json:"kind"`
}

func alertEvent(kind string, now time.Time) types.AlertEvent {
	payload, _ := json.Marshal(map[string]any{"Details": map[string]any{"Team": "OTT", "Player": "TEST PLAYER", "Assists": []string{"TEST ASSIST", ""}, "Infraction": "TRIPPING", "Minutes": 2, "Clock": "12:34"}})
	return types.AlertEvent{Type: "benwiebe/plugin-hockey/" + kind, OccurredAt: now, ExpiresAt: now.Add(20 * time.Second), Duration: 6 * time.Second, Payload: payload}
}

func (s *source) Start(parent context.Context) error {
	ctx, cancel := context.WithCancel(parent)
	s.cancel = cancel
	go func() {
		defer close(s.done)
		client := s.client
		if client == nil {
			client = &http.Client{Timeout: 2 * time.Second}
		}
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		seen := 0
		initialized := false
		for {
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, s.url, nil)
			resp, err := client.Do(req)
			if err == nil {
				var events []event
				if resp.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&events) == nil {
					for _, e := range events {
						if initialized && e.ID > seen && (e.Kind == "goal" || e.Kind == "penalty") {
							if s.publish != nil {
								queued := s.publish(alertEvent(e.Kind, time.Now()))
								slog.Info("benchmark hockey event", "id", e.ID, "kind", e.Kind, "queued", queued)
							}
						}
						if e.ID > seen {
							seen = e.ID
						}
					}
					initialized = true
					s.once.Do(func() { close(s.ready) })
				}
				resp.Body.Close()
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return nil
}
func (s *source) Stop() error {
	if s.cancel != nil {
		s.cancel()
		<-s.done
	}
	return nil
}
