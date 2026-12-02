package ipc

import "reflect"

// EmptyList answers a nil slice as an empty one of the same type, so a list
// method with nothing in it encodes as [] instead of null. Scripts reading
// `agentctl tasks ls` on a fresh install (jq '.[]', len()) and JS reading .length
// then need no special case. Other values, an untyped nil and nil []byte (which
// would turn from null into "") pass through unchanged.
func EmptyList(v any) any {
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Slice && rv.IsNil() && rv.Type().Elem().Kind() != reflect.Uint8 {
		return reflect.MakeSlice(rv.Type(), 0, 0).Interface()
	}
	return v
}
