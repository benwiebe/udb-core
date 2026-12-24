package config

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestManagementOriginValidation(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"http://Scoreboard.Home.Arpa:8081", "http://scoreboard.home.arpa:8081"},
		{"https://example.org:443", "https://example.org"},
		{"http://[::1]:8081", "http://[::1]:8081"},
	} {
		got, err := ParseManagementOrigin(tc.raw)
		if err != nil || got.Origin != tc.want {
			t.Errorf("%q: got %+v, %v", tc.raw, got, err)
		}
	}
	for _, raw := range []string{"", "null", "ftp://host", "http://user:password@host", "http://host/path", "http://host?query", "http://host#frag", "http://host:", "http://host:0", "http://host:99999", "http://*.example.org"} {
		if _, err := ParseManagementOrigin(raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestManagementRejectsIncompleteAuthWithoutExposingCredentials(t *testing.T) {
	for _, value := range []string{`{"username":"","password":"secret-value"}`, `{"username":"name:invalid","password":"secret-value"}`, `{"username":"name","password":""}`} {
		raw := []byte(`{"management":{"basicAuth":` + value + `}}`)
		var cfg RootConfig
		if err := json.Unmarshal(raw, &cfg); err != nil {
			t.Fatal(err)
		}
		_, _, err := parseConfig(raw)
		if err == nil || strings.Contains(err.Error(), "secret-value") {
			t.Fatalf("invalid auth: %v", err)
		}
	}
}

func TestManagementEnabledDefaultsToTrueAndCanBeDisabled(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want bool
	}{{`{}`, true}, {`{"management":{"enabled":true}}`, true}, {`{"management":{"enabled":false}}`, false}} {
		cfg, _, err := parseConfig([]byte(tc.raw))
		if err != nil {
			t.Fatal(err)
		}
		if got := cfg.Management.IsEnabled(); got != tc.want {
			t.Errorf("%s: got %v", tc.raw, got)
		}
	}
}
