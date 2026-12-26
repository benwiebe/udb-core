package benchmarkfixture

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/benwiebe/udb-plugin-library/types"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestEventsStartWithoutReplayAndPublishOnce(t *testing.T) {
	var mu sync.Mutex
	body := `[{"id":1,"kind":"goal"}]`
	s := &source{ready: make(chan struct{}), done: make(chan struct{}), client: &http.Client{Transport: transport(func(*http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}}
	if err := s.Init(context.Background(), json.RawMessage(`{"url":"http://127.0.0.1:18080/events"}`)); err != nil {
		t.Fatal(err)
	}
	received := make(chan types.AlertEvent, 2)
	s.SetAlertPublisher(func(e types.AlertEvent) bool { received <- e; return true })
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	select {
	case <-s.Ready():
	case <-time.After(3 * time.Second):
		t.Fatal("not ready")
	}
	mu.Lock()
	body = `[{"id":1,"kind":"goal"},{"id":2,"kind":"goal"},{"id":3,"kind":"penalty"}]`
	mu.Unlock()
	for _, want := range []string{"benwiebe/plugin-hockey/goal", "benwiebe/plugin-hockey/penalty"} {
		select {
		case got := <-received:
			if got.Type != want || !json.Valid(got.Payload) {
				t.Fatalf("unexpected event: %+v", got)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("event not published")
		}
	}
	select {
	case event := <-received:
		t.Fatalf("unexpected duplicate: %+v", event)
	case <-time.After(1200 * time.Millisecond):
	}
}
