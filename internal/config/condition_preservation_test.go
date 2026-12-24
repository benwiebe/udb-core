package config

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestConditionEditKeepsUnknownFieldsAndRejectsAmbiguousNestedChanges(t *testing.T) {
	old := json.RawMessage(`{"datasource":"feed","field":"state","equals":true,"futureRoot":{"keep":1},"all":[{"datasource":"feed","field":"one","equals":true,"futureNested":"keep"}]}`)
	safe := json.RawMessage(`{"datasource":"feed","field":"new-state","equals":true,"all":[{"datasource":"feed","field":"one","equals":true}]}`)
	got, err := mergeCondition(old, safe)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), `"futureRoot"`) || !strings.Contains(string(got), `"futureNested"`) || !strings.Contains(string(got), `"new-state"`) {
		t.Fatalf("lost condition data: %s", got)
	}
	unsafe := json.RawMessage(`{"datasource":"feed","field":"state","equals":true,"all":[{"datasource":"feed","field":"different","equals":true}]}`)
	if _, err := mergeCondition(old, unsafe); err == nil || !strings.Contains(err.Error(), "cannot be matched safely") {
		t.Fatalf("accepted ambiguous edit: %v", err)
	}
}
