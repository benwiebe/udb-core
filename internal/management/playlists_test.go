package management

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/scheduler"
)

func TestPlaylistAPIRequiresRevisionAndHidesPrivateConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"plugins":[{"id":"example","config":{"token":"secret"}}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	loader := config.NewConfigLoaderWithPath(path)
	if err := loader.Load(); err != nil {
		t.Fatal(err)
	}
	editor := config.NewScheduleEditor(loader, config.BoardCatalog{}, nil, func(*config.RootConfig) (config.PreparedConfig, error) {
		return config.PreparedConfig{Submit: func(applied func()) { applied() }}, nil
	})
	handler := newHandler(scheduler.NewPowerController(nil), nil, func() *config.ScheduleEditor { return editor })
	url := "http://" + testHost + "/api/playlists"
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, withDestination(httptest.NewRequest(http.MethodGet, url, nil), testHost))
	revision := resp.Header().Get("ETag")
	if resp.Code != http.StatusOK || revision == "" || strings.Contains(resp.Body.String(), "secret") {
		t.Fatalf("unexpected playlist view: %d %s", resp.Code, resp.Body)
	}
	for _, tc := range []struct {
		origin, revision string
		want             int
	}{
		{"http://another.site", revision, http.StatusForbidden},
		{"http://" + testHost, "", http.StatusPreconditionRequired},
		{"http://" + testHost, `"stale"`, http.StatusPreconditionFailed},
		{"http://" + testHost, revision, http.StatusOK},
	} {
		req := httptest.NewRequest(http.MethodPut, url, strings.NewReader(`{"playlists":[],"defaultPlaylist":""}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", tc.origin)
		req.Header.Set("If-Match", tc.revision)
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, withDestination(req, testHost))
		if resp.Code != tc.want {
			t.Fatalf("expected %d, got %d %s", tc.want, resp.Code, resp.Body)
		}
	}
}
