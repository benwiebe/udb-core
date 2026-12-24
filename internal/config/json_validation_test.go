package config

import (
	"reflect"
	"strings"
	"testing"
)

func TestConfigRejectsDuplicateKeysIncludingOpaqueSettings(t *testing.T) {
	for _, raw := range []string{
		`{"boards":[],"boards":[]}`,
		`{"boards":[{"id":"a","ID":"b"}]}`,
		`{"scheduling":{"playlists":[{"id":"a","boards":[{"board":"b","Board":"c"}]}]}}`,
		`{"boards":[{"config":{"outer":{"key":1,"key":2}}}]}`,
		`{"future":{"nested":[{"x":1,"x":2}]}}`,
		`{"management":{"basicAuth":{"username":"a","UserName":"b"}}}`,
	} {
		if _, _, err := parseConfig([]byte(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestConfigWarnsForUnknownCoreFieldsButNotPluginSettings(t *testing.T) {
	raw := []byte(`{"future":{"unrecognized":true},"FUTURE":1,"boards":[{"id":"a","futureBoard":1,"config":{"pluginKey":1,"PluginKey":2}}],"scheduling":{"playlists":[{"id":"p","boards":[{"board":"a","futureVisit":4}],"windows":[{"start":"00:00","end":"01:00","futureWindow":true}]}]}}`)
	_, fields, err := parseConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"future", "FUTURE", "boards[0].futureBoard", "scheduling.playlists[0].boards[0].futureVisit", "scheduling.playlists[0].windows[0].futureWindow"}
	if got := unknownConfigFields(fields); !reflect.DeepEqual(got, want) {
		t.Fatalf("warnings=%v want %v", got, want)
	}
	for _, warning := range unknownConfigFields(fields) {
		if strings.Contains(warning, "pluginKey") || strings.Contains(warning, "unrecognized") {
			t.Fatalf("warned inside opaque value: %s", warning)
		}
	}
}
