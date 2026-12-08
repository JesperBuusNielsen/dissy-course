package dissy_test

import (
	"encoding/json"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

func bodyAs[T any](t *testing.T, body dissy.Body) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(body, &value); err != nil {
		t.Fatalf("decode body %s: %v", body, err)
	}
	return value
}

func TestIngressViewsRejectInvalidIDsBeforeLookup(t *testing.T) {
	var messages dissy.Messages
	var inputs dissy.Inputs
	var outputs dissy.Outputs

	assertPanics(t, func() {
		_, _ = messages.Get("not-valid", "message")
	})
	assertPanics(t, func() {
		_, _ = messages.Get("party1", "not-valid")
	})
	assertPanics(t, func() {
		_, _ = messages.GetAs[string]("not-valid", "message")
	})
	assertPanics(t, func() {
		_, _ = messages.GetAs[string]("party1", "not-valid")
	})
	assertPanics(t, func() {
		_, _ = inputs.Get("not-valid")
	})
	assertPanics(t, func() {
		_, _ = inputs.GetAs[string]("not-valid")
	})
	assertPanics(t, func() {
		_, _ = inputs.Next("not-valid")
	})
	assertPanics(t, func() {
		_, _ = inputs.NextAs[string]("not-valid")
	})
	assertPanics(t, func() {
		_ = inputs.Stream("not-valid")
	})
	assertPanics(t, func() {
		_ = inputs.StreamAs[string]("not-valid")
	})
	assertPanics(t, func() {
		_, _ = outputs.Get("not-valid", "message")
	})
	assertPanics(t, func() {
		_, _ = outputs.Get("session1", "not-valid")
	})
	assertPanics(t, func() {
		_, _ = outputs.GetAs[string]("not-valid", "message")
	})
	assertPanics(t, func() {
		_, _ = outputs.GetAs[string]("session1", "not-valid")
	})
	assertPanics(t, func() {
		_, _ = outputs.Next("not-valid", "message")
	})
	assertPanics(t, func() {
		_, _ = outputs.Next("session1", "not-valid")
	})
	assertPanics(t, func() {
		_, _ = outputs.NextAs[string]("not-valid", "message")
	})
	assertPanics(t, func() {
		_, _ = outputs.NextAs[string]("session1", "not-valid")
	})
	assertPanics(t, func() {
		_ = outputs.Stream("not-valid", "message")
	})
	assertPanics(t, func() {
		_ = outputs.Stream("session1", "not-valid")
	})
	assertPanics(t, func() {
		_ = outputs.StreamAs[string]("not-valid", "message")
	})
	assertPanics(t, func() {
		_ = outputs.StreamAs[string]("session1", "not-valid")
	})
}

func assertPanics(t *testing.T, action func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatal("action did not panic")
		}
	}()
	action()
}
