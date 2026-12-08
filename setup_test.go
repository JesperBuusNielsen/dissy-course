package dissy

import (
	"errors"
	"strings"
	"testing"
)

// Setup-error assertions inspect the original error carried by a panic.
// Unexpected non-error panics propagate so they cannot pass a validation test.
func setupError(action func()) (err error) {
	defer func() {
		if failure := recover(); failure != nil {
			var ok bool
			err, ok = failure.(error)
			if !ok {
				panic(failure)
			}
		}
	}()
	action()
	return nil
}

func TestNewPartyPanicsOnInvalidSetup(t *testing.T) {
	for _, test := range []struct {
		name  string
		build func()
		want  string
	}{
		{"empty ID", func() { NewParty("") }, "invalid party ID"},
		{"invalid ID", func() { NewParty("P-1") }, "invalid party ID"},
		{"nil library", func() { NewParty("P1", nil) }, "nil library"},
		{"multiple libraries", func() { NewParty("P1", NewLibrary(), NewLibrary()) }, "at most one library"},
		{"owned library", func() {
			library := NewLibrary()
			library.Register[preparedBaseMachine]("base")
			NewParty("P1", library)
			NewParty("P2", library)
		}, "belongs to party"},
		{"nil base", func() {
			library := NewLibrary()
			library.RegisterFactory("base", func() *preparedBaseMachine { return nil })
			NewParty("P1", library)
		}, "returned nil"},
		{"reused base", func() {
			machine := &preparedBaseMachine{}
			library := NewLibrary()
			library.RegisterFactory("base", func() *preparedBaseMachine { return machine })
			NewParty("P1", library)
			NewParty("P1", library)
		}, "more than once"},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := setupError(test.build)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("panic error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestSetupPreservesOriginalError(t *testing.T) {
	want := errors.New("base construction failed")
	library := NewLibrary()
	library.RegisterFactory("base", func() *preparedBaseMachine { panic(want) })
	if got := setupError(func() { NewParty("P1", library) }); got != want {
		t.Fatalf("constructor panic = %v, want original error", got)
	}
	if got := setupError(func() { panicOnError(want) }); got != want {
		t.Fatalf("setup panic = %v, want original error", got)
	}
}
