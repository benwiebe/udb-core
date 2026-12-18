package management

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/scheduler"
)

const testHost = "192.168.1.50:8081"

func withDestination(r *http.Request, target string) *http.Request {
	addr := net.TCPAddrFromAddrPort(netip.MustParseAddrPort(target))
	return r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, addr))
}

func TestPowerOverrideAPI(t *testing.T) {
	power := scheduler.NewPowerController(nil)
	handler := newHandler(power, nil, nil)
	put := func(mode string) powerStatus {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, "http://"+testHost+"/api/power/override", strings.NewReader(`{"mode":"`+mode+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://"+testHost)
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, withDestination(req, testHost))
		var body powerStatus
		if err := json.Unmarshal(resp.Body.Bytes(), &body); resp.Code != http.StatusOK || err != nil {
			t.Fatalf("%s: %d %s (%v)", mode, resp.Code, resp.Body, err)
		}
		return body
	}
	before := time.Now()
	off := put("sleep")
	if !off.DesiredOff || off.DisplayOff || off.ScheduledOff ||
		off.OverrideUntil.Before(before.Add(time.Hour)) || off.OverrideUntil.After(time.Now().Add(time.Hour)) {
		t.Fatalf("unexpected status for temporary sleep: %+v", off)
	}
	if awake := put("wake"); awake.DesiredOff || awake.OverrideUntil.IsZero() {
		t.Fatalf("wake should replace the power override: %+v", awake)
	}
	if scheduled := put("schedule"); scheduled.DesiredOff || !scheduled.OverrideUntil.IsZero() {
		t.Fatalf("resume should clear the override: %+v", scheduled)
	}
}

func TestPowerOverrideBrowserRequestChecks(t *testing.T) {
	for _, tc := range []struct {
		name, host, origin, media, body string
		want                            int
	}{
		{"unexpected host", "example.org", "http://example.org", "application/json", `{"mode":"sleep"}`, 421},
		{"wrong origin", testHost, "http://example.org", "application/json", `{"mode":"sleep"}`, 403},
		{"missing origin", testHost, "", "application/json", `{"mode":"sleep"}`, 403},
		{"plain text", testHost, "http://" + testHost, "text/plain", `{"mode":"sleep"}`, 415},
		{"trailing payload", testHost, "http://" + testHost, "application/json", `{"mode":"sleep"} {}`, 400},
		{"unknown mode", testHost, "http://" + testHost, "application/json", `{"mode":"unknown"}`, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			power := scheduler.NewPowerController(nil)
			req := httptest.NewRequest(http.MethodPut, "http://"+tc.host+"/api/power/override", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", tc.media)
			req.Header.Set("Origin", tc.origin)
			resp := httptest.NewRecorder()
			newHandler(power, nil, nil).ServeHTTP(resp, withDestination(req, testHost))
			if resp.Code != tc.want || power.Status().DesiredOff {
				t.Fatalf("expected %d and unchanged policy, got %d, %+v", tc.want, resp.Code, power.Status())
			}
		})
	}
}

func TestManagementListenerAddresses(t *testing.T) {
	for _, listen := range []string{"", ":8090", "0.0.0.0:8090", "127.0.0.1:8090", "[::]:8090", "[::1]:8090"} {
		want := listen
		if listen == "" {
			want = ":8081"
		}
		if got, err := listenAddress(listen); err != nil || got != want {
			t.Errorf("listen %q got %q, %v, want %q", listen, got, err, want)
		}
	}
	for _, listen := range []string{"8081", ":0", "[::]:0", ":65536", "localhost:8081", "[ff02::1]:8081"} {
		if _, err := listenAddress(listen); err == nil {
			t.Errorf("accepted invalid address %q", listen)
		}
	}
}

func TestWildcardHandlerAcceptsEachConnectionIP(t *testing.T) {
	for _, tc := range []struct{ destination, host string }{
		{"192.168.1.50:8081", "192.168.1.50:8081"},
		{"192.168.1.51:8081", "192.168.1.51:8081"},
		{"[::ffff:192.168.1.50]:8081", "192.168.1.50:8081"},
		{"[::1]:8081", "[::1]:8081"},
		{"192.168.1.50:80", "192.168.1.50"},
		{"[::1]:80", "[::1]"},
	} {
		t.Run(tc.destination, func(t *testing.T) {
			handler := newHandler(scheduler.NewPowerController(nil), nil, nil)
			req := httptest.NewRequest(http.MethodGet, "http://"+tc.host+"/api/status", nil)
			resp := httptest.NewRecorder()
			handler.ServeHTTP(resp, withDestination(req, tc.destination))
			if resp.Code != http.StatusOK {
				t.Fatalf("got %d for host %q at %q", resp.Code, tc.host, tc.destination)
			}
		})
	}
}

func TestPowerStatusIncludesScheduleAndKeepsGETReadOnly(t *testing.T) {
	start := time.Now().UTC().Truncate(time.Minute)
	schedule, err := scheduler.NewPowerSchedule(config.SchedulingConfig{Timezone: "UTC"}, config.PowerManagementConfig{
		OffHours: []config.WeeklyWindowConfig{{Start: start.Format("15:04"), End: start.Add(time.Hour).Format("15:04")}},
	}, 100)
	if err != nil {
		t.Fatal(err)
	}
	power := scheduler.NewPowerController(schedule)
	handler := newHandler(power, nil, nil)
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, withDestination(httptest.NewRequest(http.MethodGet, "http://"+testHost+"/api/status", nil), testHost))
	var body powerStatus
	if err := json.Unmarshal(resp.Body.Bytes(), &body); resp.Code != http.StatusOK || err != nil {
		t.Fatalf("status: %d %s (%v)", resp.Code, resp.Body, err)
	}
	if body.DisplayOff || !body.DesiredOff || !body.ScheduledOff || !body.NextTransition.Equal(start.Add(time.Hour)) {
		t.Fatalf("unexpected status during scheduled off-hours: %+v", body)
	}
	resp = httptest.NewRecorder()
	handler.ServeHTTP(resp, withDestination(httptest.NewRequest(http.MethodGet, "http://"+testHost+"/api/power/override?mode=wake", nil), testHost))
	if resp.Code < 400 || !power.Status().DesiredOff {
		t.Fatal("GET changed the scheduled power state")
	}
}

func TestPlaybackAPIUsesRuntimeStatusAndSameOriginWrites(t *testing.T) {
	power := scheduler.NewPowerController(nil)
	playback := scheduler.NewPlaybackController()
	handler := newHandler(power, playback, nil)
	url := "http://" + testHost
	req := httptest.NewRequest(http.MethodGet, url+"/api/status", nil)
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, withDestination(req, testHost))
	var view struct {
		Playback scheduler.PlaybackStatus
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &view); resp.Code != http.StatusOK || err != nil ||
		view.Playback.Mode != scheduler.PlaybackAutomatic || view.Playback.Revision != 0 {
		t.Fatalf("unexpected playback status: %d %s, %v", resp.Code, resp.Body, err)
	}
	for _, tc := range []struct {
		body, origin string
		want         int
	}{
		{`{"mode":"automatic"}`, "http://example.org", http.StatusForbidden},
		{`{"mode":"invalid"}`, url, http.StatusBadRequest},
		{`{"mode":"pin","board":0}`, url, http.StatusConflict},
		{`{"mode":"automatic"}`, url, http.StatusOK},
	} {
		req := httptest.NewRequest(http.MethodPut, url+"/api/playback", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", tc.origin)
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, withDestination(req, testHost))
		if resp.Code != tc.want {
			t.Fatalf("request %s returned %d %s, want %d", tc.body, resp.Code, resp.Body, tc.want)
		}
	}
}
