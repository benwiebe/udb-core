package config

import (
	"strings"
	"testing"

	"github.com/benwiebe/udb-plugin-library/types"
)

func TestRenderingScalingDefaultsAndValidation(t *testing.T) {
	for _, tc := range []struct {
		json  string
		want  types.ScalingPolicy
		valid bool
	}{
		{`{}`, types.ScalingBoth, true},
		{`{"rendering":{"scaling":"none"}}`, types.ScalingNone, true},
		{`{"rendering":{"scaling":"up"}}`, types.ScalingUp, true},
		{`{"rendering":{"scaling":"down"}}`, types.ScalingDown, true},
		{`{"rendering":{"scaling":"both"}}`, types.ScalingBoth, true},
		{`{"rendering":{"scaling":"invalid"}}`, "", false},
	} {
		cfg, _, err := parseConfig([]byte(tc.json))
		if tc.valid {
			if err != nil || cfg.ScalingPolicy() != tc.want {
				t.Fatalf("%s: policy %v, error %v", tc.json, cfg, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "rendering.scaling") {
			t.Fatalf("%s: error %v", tc.json, err)
		}
	}
}

func TestRenderingChangeRequiresRestart(t *testing.T) {
	_, initial, err := parseConfig([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	_, changed, err := parseConfig([]byte(`{"rendering":{"scaling":"none"}}`))
	if err != nil {
		t.Fatal(err)
	}
	fields := (&ConfigLoader{fields: initial}).restartFields(changed)
	if len(fields) != 1 || fields[0] != "rendering" {
		t.Fatalf("restart fields: %v", fields)
	}
}
