package dissy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
)

// Body is the opaque JSON representation carried by framework events. Passing
// a Body through Send, Input, or Output validates and normalizes the JSON
// token without decoding it into another Go value or wrapping it.
type Body = json.RawMessage

const rawJSONBodyType = "json"

// bodyCodec is local to a Listen. Transport uses it to check the body before making
// a message available to the party.
type bodyCodec struct {
	normalize func(json.RawMessage) (json.RawMessage, error)
}

// codecFor builds the admission check for ListenAs[T]. The accepted body keeps its
// original JSON structure.
func codecFor[T any]() bodyCodec {
	bodyType := bodyTypeName[T]()
	if bodyType == rawJSONBodyType {
		return rawJSONCodec()
	}
	return bodyCodec{
		normalize: func(raw json.RawMessage) (normalized json.RawMessage, err error) {
			defer func() {
				if failure := recover(); failure != nil {
					normalized = nil
					err = fmt.Errorf("decode %s body panicked: %v", bodyType, failure)
				}
			}()
			var value T
			if err := json.Unmarshal(raw, &value); err != nil {
				return nil, err
			}
			return normalizeJSON(raw)
		},
	}
}

// rawJSONCodec accepts every valid JSON value without interpreting it as an
// application Go type. This is the codec behind an untyped Listen.
func rawJSONCodec() bodyCodec {
	return bodyCodec{
		normalize: normalizeJSON,
	}
}

// normalizeJSON produces the framework's detached representation of one opaque JSON
// value.
func normalizeJSON(raw json.RawMessage) (json.RawMessage, error) {
	if !json.Valid(raw) {
		return nil, fmt.Errorf("invalid JSON body")
	}
	// RawMessage tells encoding/json that raw is already one JSON value. Marshal
	// therefore removes insignificant whitespace and applies the same escaping
	// used by event, packet, and snapshot envelopes without adding a JSON string
	// layer. Applying this operation again produces the same bytes.
	return json.Marshal(json.RawMessage(raw))
}

// bodyTypeName names a local decode type in diagnostics, with a special name for an
// opaque Body.
func bodyTypeName[T any]() string {
	typeOf := reflect.TypeFor[T]()
	if typeOf == reflect.TypeFor[json.RawMessage]() {
		return rawJSONBodyType
	}
	if typeOf.Name() != "" && typeOf.PkgPath() != "" {
		return typeOf.PkgPath() + "." + typeOf.Name()
	}
	return typeOf.String()
}

// encodeBody takes ownership of a protocol value as JSON at a framework boundary
// such as Send, Input or Output.
func encodeBody[T any](value T) json.RawMessage {
	// Body is already the framework's wire representation. Copy it at the API
	// boundary so later mutation of the caller's byte slice cannot alter an
	// event, but do not wrap or re-marshal it.
	if raw, ok := any(value).(json.RawMessage); ok {
		body, err := normalizeJSON(raw)
		if err != nil {
			panic(Violation{Message: fmt.Sprintf("encode body: %v", err)})
		}
		return body
	}
	body, err := json.Marshal(value)
	if err != nil {
		panic(Violation{Message: fmt.Sprintf("encode %s body: %v", bodyTypeName[T](), err)})
	}
	return body
}

// decodeBody implements strict typed reads from a recorded Body.
func decodeBody[T any](body json.RawMessage) T {
	return Unmar[T](body)
}

// mustNormalizeBody gives a reader independent JSON bytes for a value already
// accepted into history.
func mustNormalizeBody(body json.RawMessage) json.RawMessage {
	normalized, err := normalizeJSON(body)
	if err != nil {
		panic(Violation{Message: fmt.Sprintf("normalize stored JSON body: %v", err)})
	}
	return normalized
}

// cloneBody copies opaque bytes when an event crosses an ownership boundary.
func cloneBody(body json.RawMessage) json.RawMessage {
	return append(json.RawMessage(nil), body...)
}

// equalBodies compares JSON spellings after removing insignificant whitespace.
// Object member order remains significant.
func equalBodies(left, right json.RawMessage) bool {
	var compactLeft bytes.Buffer
	var compactRight bytes.Buffer
	if json.Compact(&compactLeft, left) != nil || json.Compact(&compactRight, right) != nil {
		return bytes.Equal(left, right)
	}
	return bytes.Equal(compactLeft.Bytes(), compactRight.Bytes())
}
