package dissy

import (
	"encoding/json"
	"fmt"
)

// Unmar decodes an opaque body as T, panicking with a Violation if decoding
// fails. When T is Body, it returns a normalized, detached copy of the JSON.
func Unmar[T any](body Body) T {
	value, err := unmarshalBody[T](body)
	if err != nil {
		if bodyTypeName[T]() == rawJSONBodyType {
			panic(Violation{Message: fmt.Sprintf("normalize stored JSON body: %v", err)})
		}
		panic(Violation{Message: fmt.Sprintf("decode stored body as %s: %v", bodyTypeName[T](), err)})
	}
	return value
}

// UnmarQ decodes an opaque body as T. A decoding error returns a fresh zero
// value and false, discarding any partially decoded result. A decoded zero
// value still returns true. Custom UnmarshalJSON panics propagate.
func UnmarQ[T any](body Body) (T, bool) {
	value, err := unmarshalBody[T](body)
	return value, err == nil
}

// UnmarZ decodes an opaque body as T, using a fresh zero value if decoding
// fails. It intentionally makes malformed data indistinguishable from that
// zero value. Custom UnmarshalJSON panics propagate.
func UnmarZ[T any](body Body) T {
	value, _ := unmarshalBody[T](body)
	return value
}

// unmarshalBody is the shared decode boundary. It discards any partially decoded Go
// value on error.
func unmarshalBody[T any](body Body) (T, error) {
	if bodyTypeName[T]() == rawJSONBodyType {
		normalized, err := normalizeJSON(body)
		if err != nil {
			var zero T
			return zero, err
		}
		return any(normalized).(T), nil
	}
	var value T
	if err := json.Unmarshal(body, &value); err != nil {
		var zero T
		return zero, err
	}
	return value, nil
}
