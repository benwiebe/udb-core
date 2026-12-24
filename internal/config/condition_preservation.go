package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
)

func rawField(object map[string]json.RawMessage, name string) json.RawMessage {
	for key, value := range object {
		if strings.EqualFold(key, name) {
			return value
		}
	}
	return nil
}

// mergeCondition keeps unknown fields at the edited condition's root. A list
// of nested conditions has no editor-provided identities, so changing a list
// containing unknown fields would be ambiguous and is rejected.
func mergeCondition(previous, updated json.RawMessage) (json.RawMessage, error) {
	if len(previous) == 0 {
		return updated, nil
	}
	var oldValue, newValue ConditionConfig
	if err := json.Unmarshal(previous, &oldValue); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(updated, &newValue); err != nil {
		return nil, err
	}
	if reflect.DeepEqual(oldValue, newValue) {
		return previous, nil
	}
	var oldObject, newObject map[string]json.RawMessage
	if err := json.Unmarshal(previous, &oldObject); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(updated, &newObject); err != nil {
		return nil, err
	}
	for _, name := range []string{"all", "any"} {
		original := rawField(oldObject, name)
		if len(original) == 0 {
			continue
		}
		dec := json.NewDecoder(bytes.NewReader(original))
		dec.UseNumber()
		var warnings []string
		if err := scanConfigValue(dec, reflect.TypeOf([]ConditionConfig{}), name, &warnings); err != nil {
			return nil, err
		}
		if len(warnings) == 0 {
			continue
		}
		changed := rawField(newObject, name)
		var oldList, newList []ConditionConfig
		if err := json.Unmarshal(original, &oldList); err != nil {
			return nil, err
		}
		if len(changed) == 0 || json.Unmarshal(changed, &newList) != nil || !reflect.DeepEqual(oldList, newList) {
			return nil, fmt.Errorf("cannot change condition %s because nested unknown fields cannot be matched safely", name)
		}
		setConfigField(newObject, name, original)
	}
	known := jsonFields(reflect.TypeOf(ConditionConfig{}))
	for key, value := range oldObject {
		recognized := false
		for _, field := range known {
			if strings.EqualFold(field.name, key) {
				recognized = true
				break
			}
		}
		if !recognized {
			newObject[key] = value
		}
	}
	return json.Marshal(newObject)
}
