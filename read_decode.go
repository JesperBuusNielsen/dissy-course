package dissy

import "fmt"

// GetAsQ separates availability from decoding: absent is (zero, false, false),
// malformed for T is (zero, true, false), and success is (value, true, true).
func (messages Messages) GetAsQ[T any](from ID, mid ID) (T, bool, bool) {
	body, available := messages.Get(from, mid)
	return checkedRead[T](body, available)
}

// GetAsZ deliberately interprets a present body as T or its fresh zero value.
// The boolean reports availability only. Defaulting records a local diagnostic
// alongside the reading activation and does not fail the Party.
func (messages Messages) GetAsZ[T any](from ID, mid ID) (T, bool) {
	body, available := messages.Get(from, mid)
	return defaultRead[T](body, available, func(typeName string, err error) {
		if messages.store.warn != nil {
			messages.store.warn(mid, fmt.Sprintf("Messages.GetAsZ(%q, %q)", from, mid), typeName, err)
		}
	})
}

// GetAsQ reports availability and decoding success separately.
func (inputs Inputs) GetAsQ[T any](mid ID) (T, bool, bool) {
	body, available := inputs.Get(mid)
	return checkedRead[T](body, available)
}

// GetAsZ returns a value or a fresh zero, with an availability-only boolean.
func (inputs Inputs) GetAsZ[T any](mid ID) (T, bool) {
	body, available := inputs.Get(mid)
	return defaultRead[T](body, available, func(typeName string, err error) {
		if inputs.store.warn != nil {
			inputs.store.warn(mid, fmt.Sprintf("Inputs.GetAsZ(%q)", mid), typeName, err)
		}
	})
}

// GetAsQ reports availability and decoding success separately.
func (outputs Outputs) GetAsQ[T any](child ID, mid ID) (T, bool, bool) {
	body, available := outputs.Get(child, mid)
	return checkedRead[T](body, available)
}

// GetAsZ returns a value or a fresh zero, with an availability-only boolean.
func (outputs Outputs) GetAsZ[T any](child ID, mid ID) (T, bool) {
	body, available := outputs.Get(child, mid)
	return defaultRead[T](body, available, func(typeName string, err error) {
		if outputs.store.warn != nil {
			outputs.store.warn(mid, fmt.Sprintf("Outputs.GetAsZ(%q, %q)", child, mid), typeName, err)
		}
	})
}

// GetAsQ reads a visible root output, reporting availability and decoding
// separately. The ordinary output-persistence boundary still applies.
func (party *Party) GetAsQ[T any](mid ID) (T, bool, bool) {
	body, available := party.Get(mid)
	return checkedRead[T](body, available)
}

// GetAsZ interprets a visible root output as T, defaulting to zero on a decode
// error. Its external-read annotation is local and is not recreated by replay.
func (party *Party) GetAsZ[T any](mid ID) (T, bool) {
	mustValidID("output", mid)
	var value T
	_, available := party.readRootOutputs(func(root *actorRuntime) (Body, bool) {
		position := root.rootOutputs.next[mid]
		body, found := party.rootOutputAt(root, mid, position)
		value, _ = defaultRead[T](body, found, func(typeName string, err error) {
			remaining := position
			for index, event := range root.history {
				if event.isPartyOutput() && event.MID == mid {
					if remaining > 0 {
						remaining--
						continue
					}
					root.warnDecoding(index, fmt.Sprintf("Party.GetAsZ(%q)", mid), typeName, err, true)
					break
				}
			}
		})
		return body, found
	})
	return value, available
}

// checkedRead preserves the distinction between an empty port and a present value
// which failed typed decoding.
func checkedRead[T any](body Body, available bool) (T, bool, bool) {
	if !available {
		var zero T
		return zero, false, false
	}
	value, decoded := UnmarQ[T](body)
	return value, true, decoded
}

// defaultRead keeps a present value available even on a type mismatch, returning a
// fresh zero and reporting the local diagnostic.
func defaultRead[T any](body Body, available bool, warn func(string, error)) (T, bool) {
	if !available {
		var zero T
		return zero, false
	}
	value, err := unmarshalBody[T](body)
	if err != nil {
		warn(bodyTypeName[T](), err)
	}
	return value, true
}
