package dissy

import (
	"slices"
	"testing"
)

// These closures exercise the public views while allowing each case to append
// an ingress value without constructing a scheduler for the cursor-only checks.
type peekStreamAccess struct {
	get        func() (Body, bool)
	getAs      func() (int, bool)
	getAsQ     func() (int, bool, bool)
	getAsZ     func() (int, bool)
	next       func() (Body, bool)
	copiedNext func() (int, bool)
	stream     *Stream[Body]
	append     func(Body)
}

func TestStreamGetPeeksAtSharedDefaultCursor(t *testing.T) {
	inputs := Inputs{store: &inputStore{
		values: make(map[ID][]storedValue), next: make(map[ID]int),
	}}
	inputCopy := inputs
	outputs := Outputs{store: &outputStore{
		values: make(map[localOutputKey][]storedValue), next: make(map[localOutputKey]int),
	}}
	outputCopy := outputs
	outputKey := localOutputKey{child: "child", mid: "items"}
	for _, test := range []struct {
		name string
		port peekStreamAccess
	}{
		{"Inputs", peekStreamAccess{
			get:        func() (Body, bool) { return inputs.Get("items") },
			getAs:      func() (int, bool) { return inputs.GetAs[int]("items") },
			getAsQ:     func() (int, bool, bool) { return inputs.GetAsQ[int]("items") },
			getAsZ:     func() (int, bool) { return inputs.GetAsZ[int]("items") },
			next:       func() (Body, bool) { return inputs.Next("items") },
			copiedNext: func() (int, bool) { return inputCopy.NextAs[int]("items") },
			stream:     inputs.Stream("items"),
			append: func(body Body) {
				inputs.store.values["items"] = append(inputs.store.values["items"], storedValue{body: body})
			},
		}},
		{"Outputs", peekStreamAccess{
			get:        func() (Body, bool) { return outputs.Get("child", "items") },
			getAs:      func() (int, bool) { return outputs.GetAs[int]("child", "items") },
			getAsQ:     func() (int, bool, bool) { return outputs.GetAsQ[int]("child", "items") },
			getAsZ:     func() (int, bool) { return outputs.GetAsZ[int]("child", "items") },
			next:       func() (Body, bool) { return outputs.Next("child", "items") },
			copiedNext: func() (int, bool) { return outputCopy.NextAs[int]("child", "items") },
			stream:     outputs.Stream("child", "items"),
			append: func(body Body) {
				outputs.store.values[outputKey] = append(outputs.store.values[outputKey], storedValue{body: body})
			},
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			port := test.port
			requirePeekInt(t, port, 0, false)
			for _, body := range []Body{Body(`11`), Body(`22`), Body(`"not an integer"`)} {
				port.append(body)
			}
			for range 2 {
				requirePeekInt(t, port, 11, true)
			}
			body, _ := port.get()
			body[0] = '9'
			if value, ok := port.copiedNext(); !ok || value != 11 {
				t.Fatalf("copied view NextAs = %d, %v; want 11, true", value, ok)
			}
			requirePeekInt(t, port, 22, true)
			if first, ok := port.stream.Next(); !ok || string(first) != "11" {
				t.Fatalf("independent stream = %s, %v; want 11, true", first, ok)
			}
			requirePeekInt(t, port, 22, true)
			if body, ok := port.next(); !ok || string(body) != "22" {
				t.Fatalf("Next = %s, %v; want 22, true", body, ok)
			}

			// Decoding policy does not consume the malformed-but-present value.
			if value, available, decoded := port.getAsQ(); value != 0 || !available || decoded {
				t.Fatalf("malformed GetAsQ = %d, %v, %v", value, available, decoded)
			}
			if value, available := port.getAsZ(); value != 0 || !available {
				t.Fatalf("malformed GetAsZ = %d, %v", value, available)
			}
			func() {
				defer func() {
					if recover() == nil {
						t.Fatal("strict GetAs accepted the malformed integer")
					}
				}()
				_, _ = port.getAs()
			}()
			if body, ok := port.get(); !ok || string(body) != `"not an integer"` {
				t.Fatalf("Get after typed reads = %s, %v", body, ok)
			}
			if body, ok := port.next(); !ok || string(body) != `"not an integer"` {
				t.Fatalf("Next after typed reads = %s, %v", body, ok)
			}
			requirePeekInt(t, port, 0, false)
			if _, ok := port.next(); ok {
				t.Fatal("exhausted Next returned a value")
			}
			port.append(Body(`33`))
			requirePeekInt(t, port, 33, true)
			if value, ok := port.copiedNext(); !ok || value != 33 {
				t.Fatalf("NextAs after append = %d, %v; want 33, true", value, ok)
			}
			requirePeekInt(t, port, 0, false)
			if second, ok := port.stream.Next(); !ok || string(second) != "22" {
				t.Fatalf("independent stream moved with default cursor: %s, %v", second, ok)
			}
			requirePeekInt(t, port, 0, false)
		})
	}
}

func requirePeekInt(t *testing.T, port peekStreamAccess, want int, available bool) {
	t.Helper()
	body, ok := port.get()
	if ok != available || (available && Unmar[int](body) != want) || (!available && body != nil) {
		t.Fatalf("Get = %s, %v; want %d, %v", body, ok, want, available)
	}
	if value, ok := port.getAs(); value != want || ok != available {
		t.Fatalf("GetAs = %d, %v; want %d, %v", value, ok, want, available)
	}
	if value, ok, decoded := port.getAsQ(); value != want || ok != available || decoded != available {
		t.Fatalf("GetAsQ = %d, %v, %v; want %d, %v, %v", value, ok, decoded, want, available, available)
	}
	if value, ok := port.getAsZ(); value != want || ok != available {
		t.Fatalf("GetAsZ = %d, %v; want %d, %v", value, ok, want, available)
	}
}

type peekReplayParent struct {
	Ports
	started  Once
	received int
}

func (machine *peekReplayParent) Activate(schedule *Schedule) {
	if machine.started.First() {
		schedule.Type("child", "Child")
		schedule.Input("child", "items", 11)
		schedule.Input("child", "items", 22)
	}
	if value, ok := machine.Outputs.GetAs[int]("child", "items"); ok {
		consumed, present := machine.Outputs.NextAs[int]("child", "items")
		if !present || value != consumed {
			panic("output Get and Next disagreed")
		}
		schedule.Output("items", value)
		machine.received++
		if machine.received == 1 {
			schedule.Input("child", "items", 33)
		}
	}
}

type peekReplayChild struct{ Ports }

func (machine *peekReplayChild) Activate(schedule *Schedule) {
	if value, ok := machine.Inputs.GetAs[int]("items"); ok {
		consumed, present := machine.Inputs.NextAs[int]("items")
		if !present || value != consumed {
			panic("input Get and Next disagreed")
		}
		schedule.Output("items", value)
	}
}

func TestStreamGetAndNextReconstructTogetherDuringReplay(t *testing.T) {
	library := NewLibrary()
	library.Register[peekReplayParent]("base")
	library.Register[peekReplayChild]("Child")
	party := newIncrementalReplayParty(t, "P1", library, NewInMemoryTransport())
	t.Cleanup(func() {
		if err := party.persistence().Close(); err != nil {
			t.Error(err)
		}
	})
	for _, sid := range []SID{"/base", "/base/child", "/base", "/base/child", "/base"} {
		if err := party.Step(sid); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := party.Snapshot(); err != nil {
		t.Fatal(err)
	}
	parentHistory, childHistory := party.History("/base"), party.History("/base/child")
	if err := party.Crash(); err != nil {
		t.Fatal(err)
	}
	finishIncrementalReplay(t, party)
	if !eventsEqual(party.History("/base"), parentHistory) || !eventsEqual(party.History("/base/child"), childHistory) {
		t.Fatal("replay duplicated or changed the mixed-read stream history")
	}
	for _, sid := range []SID{"/base/child", "/base"} {
		if err := party.Step(sid); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := party.Snapshot(); err != nil {
		t.Fatal(err)
	}
	var got []int
	for value, ok := party.NextAs[int]("items"); ok; value, ok = party.NextAs[int]("items") {
		got = append(got, value)
	}
	if !slices.Equal(got, []int{11, 22, 33}) {
		t.Fatalf("replayed and continued mixed-read stream = %v, want [11 22 33]", got)
	}
}
