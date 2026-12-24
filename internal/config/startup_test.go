package config

import (
	"strings"
	"testing"
	"time"
)

func TestStartupTimeoutDefaultsAndOverrides(t *testing.T) {
	cfg, _, err := parseConfig([]byte(`{"startup":{"timeoutSeconds":25,"datasourceTimeoutSeconds":8},"datasources":[{"id":"slow","startupTimeoutSeconds":12},{}]}`))
	if err != nil {
		t.Fatal(err)
	}
	global, perSource, err := cfg.StartupDurations()
	if err != nil || global != 25*time.Second || perSource != 8*time.Second {
		t.Fatalf("got %s, %s, %v", global, perSource, err)
	}
	first, _ := cfg.Datasources[0].StartupTimeout(perSource)
	second, _ := cfg.Datasources[1].StartupTimeout(perSource)
	if first != 12*time.Second || second != 8*time.Second {
		t.Fatalf("source timeouts %s, %s", first, second)
	}
	defaults, _, err := parseConfig([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	global, perSource, _ = defaults.StartupDurations()
	if global != 30*time.Second || perSource != 10*time.Second {
		t.Fatalf("defaults %s, %s", global, perSource)
	}
}

func TestStartupRejectsInvalidTimeouts(t *testing.T) {
	for _, tc := range []struct{ raw, path string }{
		{`{"startup":{"timeoutSeconds":0}}`, "startup.timeoutSeconds"},
		{`{"startup":{"datasourceTimeoutSeconds":-1}}`, "startup.datasourceTimeoutSeconds"},
		{`{"datasources":[{"startupTimeoutSeconds":0}]}`, "datasources[0]"},
		{`{"startup":{"timeoutSeconds":9223372036854775807}}`, "startup.timeoutSeconds"},
	} {
		_, _, err := parseConfig([]byte(tc.raw))
		if err == nil || !strings.Contains(err.Error(), tc.path) {
			t.Fatalf("%s: got %v, want path %s", tc.raw, err, tc.path)
		}
	}
}

func TestStartupChangesRequireRestart(t *testing.T) {
	_, initial, err := parseConfig([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	_, changed, err := parseConfig([]byte(`{"startup":{"timeoutSeconds":15}}`))
	if err != nil {
		t.Fatal(err)
	}
	loader := &ConfigLoader{fields: initial}
	fields := loader.restartFields(changed)
	if len(fields) != 1 || fields[0] != "startup" {
		t.Fatalf("restart fields %v", fields)
	}
}
