package util

import (
	"iter"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

// Inputs consumes the unread values of one input stream through its ordinary
// NextAs cursor. Breaking leaves subsequent values for a later iteration.
// Use dissy.Body for opaque JSON; this does not create an independent cursor.
// Get peeks at the same next unread item. Ranging over Inputs consumes it, just
// as a direct call to NextAs would.
func Inputs[T any](inputs dissy.Inputs, mid dissy.ID) iter.Seq[T] {
	return func(yield func(T) bool) {
		for {
			value, ok := inputs.NextAs[T](mid)
			if !ok || !yield(value) {
				return
			}
		}
	}
}

// Outputs consumes one child's output stream through its ordinary NextAs
// cursor, with the same early-break behavior as Inputs.
// The parent identifies the stream by the local child name and output MID.
func Outputs[T any](outputs dissy.Outputs, child, mid dissy.ID) iter.Seq[T] {
	return func(yield func(T) bool) {
		for {
			value, ok := outputs.NextAs[T](child, mid)
			if !ok || !yield(value) {
				return
			}
		}
	}
}
