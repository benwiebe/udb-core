package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"strings"
	"unicode"
)

const unknownFieldsKey = "\x00udbUnknownFields"

var rawJSONType = reflect.TypeOf(json.RawMessage{})

type jsonField struct {
	name string
	typ  reflect.Type
}

// validateConfigJSON checks duplicates in every object and collects unknown
// fields only within Core-owned structs. Raw plugin settings remain opaque.
func validateConfigJSON(data []byte) ([]string, error) {
	return validateJSONKeys(data, reflect.TypeOf(RootConfig{}))
}

// ValidateJSONKeys rejects duplicate keys before decoding an API request.
func ValidateJSONKeys(data []byte, target any) error {
	_, err := validateJSONKeys(data, reflect.TypeOf(target))
	return err
}

func validateJSONKeys(data []byte, typ reflect.Type) ([]string, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var warnings []string
	if err := scanConfigValue(dec, typ, "", &warnings); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("unexpected JSON after configuration")
		}
		return nil, err
	}
	return warnings, nil
}

func dereferenceJSONType(t reflect.Type) reflect.Type {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == rawJSONType {
		return nil
	}
	return t
}

func jsonFields(t reflect.Type) []jsonField {
	t = dereferenceJSONType(t)
	if t == nil || t.Kind() != reflect.Struct {
		return nil
	}
	var out []jsonField
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" {
			continue
		}
		tag := strings.Split(f.Tag.Get("json"), ",")[0]
		if tag == "-" {
			continue
		}
		if f.Anonymous && tag == "" {
			out = append(out, jsonFields(f.Type)...)
			continue
		}
		if tag == "" {
			tag = f.Name
		}
		out = append(out, jsonField{tag, f.Type})
	}
	return out
}

func configPath(parent, key string) string {
	simple := key != ""
	for i, r := range key {
		if !(unicode.IsLetter(r) || r == '_' || (i > 0 && unicode.IsDigit(r))) {
			simple = false
			break
		}
	}
	if simple {
		if parent == "" {
			return key
		}
		return parent + "." + key
	}
	return parent + "[" + strconv.Quote(key) + "]"
}

func scanConfigValue(dec *json.Decoder, typ reflect.Type, path string, warnings *[]string) error {
	token, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	typ = dereferenceJSONType(typ)
	switch delim {
	case '{':
		fields := jsonFields(typ)
		coreObject := typ != nil && typ.Kind() == reflect.Struct
		exact := map[string]bool{}
		known := map[string]string{}
		for dec.More() {
			token, err = dec.Token()
			if err != nil {
				return err
			}
			key, ok := token.(string)
			if !ok {
				return fmt.Errorf("invalid object key")
			}
			fieldPath := configPath(path, key)
			if exact[key] {
				return fmt.Errorf("duplicate JSON key at %s", fieldPath)
			}
			exact[key] = true
			var child reflect.Type
			if coreObject {
				var match *jsonField
				for i := range fields {
					if strings.EqualFold(fields[i].name, key) {
						match = &fields[i]
						break
					}
				}
				if match == nil {
					*warnings = append(*warnings, fieldPath)
				} else {
					if first, exists := known[match.name]; exists {
						return fmt.Errorf("keys %q and %q both name %s", first, key, configPath(path, match.name))
					}
					known[match.name] = key
					child = match.typ
				}
			}
			if err := scanConfigValue(dec, child, fieldPath, warnings); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	case '[':
		var elem reflect.Type
		if typ != nil && (typ.Kind() == reflect.Slice || typ.Kind() == reflect.Array) {
			elem = typ.Elem()
		}
		for index := 0; dec.More(); index++ {
			if err := scanConfigValue(dec, elem, fmt.Sprintf("%s[%d]", path, index), warnings); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	default:
		return fmt.Errorf("unexpected JSON delimiter")
	}
}

func unknownConfigFields(fields map[string]any) []string {
	result, _ := fields[unknownFieldsKey].([]string)
	return result
}
