package plugins

import (
	"github.com/benwiebe/udb-plugin-library/types"
	"reflect"
)

func nilInstance(value any) bool {
	if value == nil {
		return true
	}
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Ptr, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}

func hasBoardRenderer(board types.Board) bool {
	if _, ok := board.(types.StaticBoard); ok {
		return true
	}
	_, ok := board.(types.DynamicBoard)
	return ok
}
