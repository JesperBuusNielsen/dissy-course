package dissy

import (
	"context"
	"reflect"
	"testing"
)

func TestCheckedAndDefaultReadsKeepAvailabilitySeparate(t *testing.T) {
	for _, test := range []struct {
		name                      string
		body                      Body
		available, decoded, value bool
	}{
		{"absent", nil, false, false, false},
		{"false", Body(`false`), true, true, false},
		{"true", Body(`true`), true, true, true},
		{"object", Body(`{"vote":true}`), true, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			messages := Messages{store: &messageStore{values: make(map[localMessageKey]storedMessage)}}
			inputs := Inputs{store: &inputStore{values: make(map[ID][]storedValue)}}
			outputs := Outputs{store: &outputStore{values: make(map[localOutputKey][]storedValue)}}
			if test.available {
				messages.store.values[localMessageKey{"P1", "vote"}] = storedMessage{body: test.body}
				inputs.store.values["vote"] = []storedValue{{body: test.body}}
				outputs.store.values[localOutputKey{"child", "vote"}] = []storedValue{{body: test.body}}
			}
			queries := []func() (bool, bool, bool){
				func() (bool, bool, bool) { return messages.GetAsQ[bool]("P1", "vote") },
				func() (bool, bool, bool) { return inputs.GetAsQ[bool]("vote") },
				func() (bool, bool, bool) { return outputs.GetAsQ[bool]("child", "vote") },
			}
			defaults := []func() (bool, bool){
				func() (bool, bool) { return messages.GetAsZ[bool]("P1", "vote") },
				func() (bool, bool) { return inputs.GetAsZ[bool]("vote") },
				func() (bool, bool) { return outputs.GetAsZ[bool]("child", "vote") },
			}
			for _, query := range queries {
				value, available, decoded := query()
				if value != test.value || available != test.available || decoded != test.decoded {
					t.Fatalf("Q = %v, %v, %v", value, available, decoded)
				}
			}
			for _, get := range defaults {
				if value, available := get(); value != test.value || available != test.available {
					t.Fatalf("Z = %v, %v", value, available)
				}
			}
		})
	}
	if _, available := (Inputs{}).GetAsZ[bool]("absent"); available {
		t.Fatal("unbound input became available")
	}
}

type defaultReadingRoot struct {
	Ports
	started Once
}

func (machine *defaultReadingRoot) Activate(schedule *Schedule) {
	if machine.started.First() {
		schedule.Type("child", "Child")
		schedule.Input("child", "flag", Body(`{"not":"a boolean"}`))
	}
	if value, available := machine.Outputs.GetAsZ[bool]("child", "flag"); available {
		_, _ = machine.Outputs.GetAsZ[bool]("child", "flag") // One annotation for repeated reads.
		body, _ := machine.Outputs.Get("child", "flag")
		schedule.Output("flag", body)
		schedule.Output("result", value)
		schedule.Terminate()
	}
}

type defaultReadingChild struct{ Ports }

func (machine *defaultReadingChild) Activate(schedule *Schedule) {
	if _, available := machine.Inputs.GetAsZ[bool]("flag"); available {
		body, _ := machine.Inputs.Get("flag")
		schedule.Output("flag", body)
		schedule.Terminate()
	}
}

func TestDefaultReadWarningsAreLocalAndRebuiltByReplay(t *testing.T) {
	library := NewLibrary()
	library.Register[defaultReadingRoot]("base")
	library.Register[defaultReadingChild]("Child")
	party := NewParty("P1", library)
	party.SetTransport(NewInMemoryTransport())
	persist, err := NewPersist(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := persist.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := party.SetPersist(persist); err != nil {
		t.Fatal(err)
	}
	for _, sid := range []SID{"/base", "/base/child", "/base"} {
		if err := party.Step(sid); err != nil {
			t.Fatal(err)
		}
	}
	if _, available := party.GetAsZ[bool]("flag"); available {
		t.Fatal("defaulting exposed a volatile root output")
	}
	if _, available, decoded := party.GetAsQ[bool]("flag"); available || decoded {
		t.Fatal("checked read exposed a volatile root output")
	}
	if _, err := party.Snapshot(); err != nil {
		t.Fatal(err)
	}
	histories := map[SID][]Event{}
	warnings := map[SID][]DecodingWarning{}
	for _, sid := range []SID{"/base", "/base/child"} {
		histories[sid] = party.History(sid)
		warnings[sid] = party.DecodingWarnings(sid)
		if len(warnings[sid]) != 1 || histories[sid][warnings[sid][0].HistoryIndex].Kind != EventActivate {
			t.Fatalf("%s activation warnings = %+v", sid, warnings[sid])
		}
	}
	if value, available, decoded := party.GetAsQ[bool]("flag"); value || !available || decoded {
		t.Fatalf("external Q = %v, %v, %v", value, available, decoded)
	}
	for range 2 {
		if value, available := party.GetAsZ[bool]("flag"); value || !available {
			t.Fatal("external Z did not default")
		}
	}
	external := party.DecodingWarnings("/base")
	if len(external) != 2 || !external[1].External || histories["/base"][external[1].HistoryIndex].Kind != EventOutput {
		t.Fatalf("external warning = %+v", external)
	}
	external[0].Message = "changed by observer"
	if !reflect.DeepEqual(party.History("/base"), histories["/base"]) || party.DecodingWarnings("/base")[0].Message == external[0].Message {
		t.Fatal("diagnostics changed history or exposed mutable state")
	}
	if err := party.Crash(); err != nil {
		t.Fatal(err)
	}
	if len(party.DecodingWarnings("/base")) != 0 {
		t.Fatal("crash retained diagnostics")
	}
	scheduler := NewFIFOScheduler()
	scheduler.Attach(party)
	if err := scheduler.RunUntilIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, sid := range []SID{"/base", "/base/child"} {
		if !reflect.DeepEqual(party.History(sid), histories[sid]) || !reflect.DeepEqual(party.DecodingWarnings(sid), warnings[sid]) {
			t.Fatalf("%s did not reconstruct its history and actor warnings", sid)
		}
	}
	if value, available := party.GetAs[bool]("result"); value || !available || party.Failure() != nil {
		t.Fatal("defaulting failed the Party or changed replayed output")
	}
}
