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
	"github.com/benwiebe/udb-core/internal/plugins"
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
		{"duplicate key", testHost, "http://" + testHost, "application/json", `{"mode":"sleep","mode":"wake"}`, 400},
		{"duplicate case variant", testHost, "http://" + testHost, "application/json", `{"mode":"sleep","Mode":"wake"}`, 400},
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

func TestConfiguredOriginsRequireMatchingHostAndOrigin(t *testing.T) {
	settings := config.ManagementConfig{AllowedOrigins: []string{"http://scoreboard.home.arpa:8081", "https://scoreboard.home.arpa"}}
	for _, tc := range []struct {
		host, origin string
		want         int
	}{
		{"scoreboard.home.arpa:8081", "http://scoreboard.home.arpa:8081", 200},
		{"scoreboard.home.arpa", "https://scoreboard.home.arpa", 200},
		{"scoreboard.home.arpa:8081", "https://scoreboard.home.arpa", 403},
		{"scoreboard.home.arpa:8081", "http://evil.example:8081", 403},
		{"evil.example:8081", "http://scoreboard.home.arpa:8081", 421},
		{testHost, "http://" + testHost, 200},
		{testHost, "https://scoreboard.home.arpa", 403},
	} {
		handler, err := configuredHandler(scheduler.NewPowerController(nil), nil, nil, settings)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPut, "http://"+tc.host+"/api/power/override", strings.NewReader(`{"mode":"sleep"}`))
		req.Header.Set("Origin", tc.origin)
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, withDestination(req, testHost))
		if resp.Code != tc.want {
			t.Errorf("host=%q origin=%q: got %d, want %d: %s", tc.host, tc.origin, resp.Code, tc.want, resp.Body)
		}
	}
}

func TestBasicAuthCoversUIAndAPI(t *testing.T) {
	settings := config.ManagementConfig{BasicAuth: &config.ManagementBasicAuth{Username: "operator", Password: "private-value"}}
	handler, err := configuredHandler(scheduler.NewPowerController(nil), nil, nil, settings)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/api/status", "/api/unknown"} {
		for _, tc := range []struct {
			user, password string
			want           int
		}{{"", "", 401}, {"operator", "wrong", 401}, {"operator", "private-value", 200}} {
			req := httptest.NewRequest(http.MethodGet, "http://"+testHost+path, nil)
			if tc.user != "" {
				req.SetBasicAuth(tc.user, tc.password)
			}
			resp := httptest.NewRecorder()
			handler.ServeHTTP(resp, withDestination(req, testHost))
			want := tc.want
			if path == "/api/unknown" && want == 200 {
				want = 404
			}
			if path == "/" && want == 200 && resp.Code == 404 {
				want = 404
			} // UI is absent in unbundled test builds.
			if resp.Code != want {
				t.Errorf("%s: got %d, want %d", path, resp.Code, want)
			}
			if want == 401 && !strings.HasPrefix(resp.Header().Get("WWW-Authenticate"), "Basic ") {
				t.Errorf("%s: missing challenge", path)
			}
			if strings.Contains(resp.Body.String(), "private-value") || strings.Contains(resp.Body.String(), "operator") {
				t.Errorf("%s: credential exposed", path)
			}
		}
	}
	req := httptest.NewRequest(http.MethodPut, "http://"+testHost+"/api/power/override", strings.NewReader(`{"mode":"sleep"}`))
	req.SetBasicAuth("operator", "private-value")
	req.Header.Set("Origin", "http://evil.example")
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, withDestination(req, testHost))
	if resp.Code != 403 {
		t.Fatalf("authentication bypassed origin check: %d", resp.Code)
	}
}

func TestStatusIncludesRuntimeWithoutExposingSettings(t *testing.T) {
	tracker := plugins.NewRuntimeStatus(&config.RootConfig{Datasources: config.DatasourcesConfig{{Id: "feed", Config: json.RawMessage(`{"token":"private-secret"}`)}}})
	handler, err := configuredHandler(scheduler.NewPowerController(nil), nil, nil, config.ManagementConfig{}, tracker.Snapshot)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "http://"+testHost+"/api/status", nil)
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, withDestination(req, testHost))
	if resp.Code != 200 || !strings.Contains(resp.Body.String(), `"state":"waiting"`) || strings.Contains(resp.Body.String(), "private-secret") {
		t.Fatalf("unexpected status: %d %s", resp.Code, resp.Body)
	}
}
