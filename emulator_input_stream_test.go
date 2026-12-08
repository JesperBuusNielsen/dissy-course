package dissy

import (
	"errors"
	"slices"
	"testing"
)

type emulatorStreamProbe struct {
	getMenu      func(*EmulatorView) EmulatorMenu
	selectChoice func(EmulatorChoice, Schedules)
}

func (probe emulatorStreamProbe) GetMenu(view *EmulatorView) EmulatorMenu { return probe.getMenu(view) }
func (probe emulatorStreamProbe) Activate(choice EmulatorChoice, schedule Schedules) {
	probe.selectChoice(choice, schedule)
}

func streamProbeParties(t *testing.T, persistent bool, probe emulatorStreamProbe) (*Party, *Party, *Scheduler) {
	t.Helper()
	binding := NewEmulator(func() Emulator { return probe })
	transport := NewInMemoryTransport()
	t.Cleanup(func() { _ = transport.Close() })
	scheduler := NewScheduler()
	party := func(id ID) *Party {
		library := NewLibrary()
		library.Register[menuApplication]("base")
		library.RegisterEmulator("Joint", binding)
		p := NewParty(id, library)
		p.SetTransport(transport)
		scheduler.Attach(p)
		if persistent {
			persist, err := NewPersist(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := persist.Close(); err != nil {
					t.Error(err)
				}
			})
			if err := p.SetPersist(persist); err != nil {
				t.Fatal(err)
			}
		}
		return p
	}
	return party("P1"), party("P2"), scheduler
}

func TestEmulatorMenuRefreshAndSelectionAreSeparate(t *testing.T) {
	var menuCalls, selections int
	var saved *Schedule
	delivered := false
	probe := emulatorStreamProbe{
		getMenu: func(view *EmulatorView) EmulatorMenu {
			menuCalls++
			value, available := view.Inputs["P2"].Get("menu")
			if delivered || !available {
				return nil
			}
			receiver := Endpoint{SID: view.SID, Party: "P2"}
			var menu EmulatorMenu
			menu.Require(EmulatorDecision{ID: "deliver", Kind: DeliverFromTo, From: receiver, To: receiver,
				MID: "result", Body: value, InputIndex: view.InputIndex("P2", "menu")}, "P2")
			return menu
		},
		selectChoice: func(choice EmulatorChoice, schedule Schedules) {
			saved = schedule["P2"]
			selections++
			if choice.ID != "deliver" {
				t.Fatalf("unexpected selection %q", choice.ID)
			}
			schedule["P2"].Output("result", choice.Value)
			delivered = true
		},
	}
	p1, p2, scheduler := streamProbeParties(t, false, probe)
	setTestMenu(t, p2, "hello")
	action := testEmulatorDecision(t, scheduler, "P2")
	before := menuCalls
	setTestMenu(t, p1, "unrelated")
	if menuCalls <= before || testEmulatorDecision(t, scheduler, "P2") != action {
		t.Fatal("new P1 input should recompute the menu and preserve P2's choice")
	}
	if selections != 0 || testEmulatorOutputCount(p2, "/base/joint") != 0 {
		t.Fatal("building a menu executed a delivery")
	}
	before = menuCalls
	_ = scheduler.Actions()
	stale := action
	stale.Order++
	if err := scheduler.Execute(stale); !errors.Is(err, ErrActionUnavailable) {
		t.Fatalf("stale choice = %v", err)
	}
	if menuCalls != before || selections != 0 {
		t.Fatal("observing the published menu or rejecting a stale choice ran emulator code")
	}
	if err := scheduler.Execute(action); err != nil {
		t.Fatal(err)
	}
	if err := scheduler.Execute(action); !errors.Is(err, ErrActionUnavailable) {
		t.Fatalf("consumed menu entry = %v", err)
	}
	if selections != 1 || testEmulatorOutputCount(p2, "/base/joint") != 1 {
		t.Fatal("only the successful selection should run Activate and produce output")
	}
	if testEmulatorOutputCount(p1, "/base/joint") != 0 {
		t.Fatal("output reached an unaddressed endpoint")
	}
	var violation Violation
	if err := setupError(func() { saved.Output("result", 2) }); !errors.As(err, &violation) {
		t.Fatalf("output after Activate returned = %v", err)
	}

}

func TestEmulatorIndexedInputsAcrossSelections(t *testing.T) {
	var cursor *Stream[string]
	var selected []string
	var ports map[ID]Inputs
	probe := emulatorStreamProbe{}
	probe.getMenu = func(view *EmulatorView) EmulatorMenu {
		ports = view.Inputs
		inputs := ports["P2"]
		if cursor == nil {
			// P1 runs first. P2 has yet to create its local endpoint.
			cursor = inputs.StreamAs[string]("menu")
		}
		for _, fresh := range view.NewInputs {
			if fresh.MID == "menu" {
				fresh.Body[0] = '!' // The notification owns its bytes.
			}
		}
		body, ok := inputs.Get("menu")
		index := view.InputIndex("P2", "menu")
		if !ok {
			if index != -1 {
				t.Errorf("absent input has history index %d", index)
			}
			return nil
		}
		body[0] = '!' // A peek also owns its bytes.
		if value, available := inputs.GetAsZ[int]("menu"); value != 0 || !available {
			t.Errorf("GetAsZ[int] on a string returned %d, %t", value, available)
		}
		value, _ := inputs.Get("menu")
		endpoint := Endpoint{SID: view.SID, Party: "P2"}
		var menu EmulatorMenu
		menu.Offer(EmulatorDecision{ID: "show", Kind: DeliverFromTo, From: endpoint,
			To: endpoint, InputIndex: index, MID: "result", Body: value})
		return menu
	}
	probe.selectChoice = func(choice EmulatorChoice, schedule Schedules) {
		if choice.ID != "show" {
			t.Errorf("wrong selected entry: %q", choice.ID)
		}
		want := Unmar[string](choice.Value)
		value, ok := ports["P2"].NextAs[string]("menu")
		independent, found := cursor.Next()
		if !ok || !found || value != want || independent != want {
			t.Errorf("selected %q, default cursor got %q (%t), independent got %q (%t)",
				want, value, ok, independent, found)
		}
		if _, available := ports["P2"].Get("menu"); available {
			t.Error("consumed input is still visible")
		}
		if other, ok := ports["P1"].GetAs[string]("menu"); !ok || other != "other" {
			t.Errorf("P1's independent input = %q, %t", other, ok)
		}
		selected = append(selected, value)
		schedule["P2"].Output("result", choice.Value)
	}
	p1, p2, scheduler := streamProbeParties(t, false, probe)
	setTestMenu(t, p1, "other")
	for ordinal, word := range []string{"first", "second"} {
		setTestMenu(t, p2, word)
		choices := scheduler.EmulatorDecisions()
		history := p2.History("/base/joint")
		// The second input follows an output, so its history index is neither
		// its MID ordinal nor its position in the input-only sequence.
		if len(choices) != 1 || choices[0].InputIndex != len(history)-1 || Unmar[string](choices[0].Body) != word {
			t.Fatalf("choice for %q with %d history events: %+v", word, len(history), choices)
		}
		warnings := p2.DecodingWarnings("/base/joint")
		if len(warnings) != ordinal+1 || warnings[ordinal].HistoryIndex != choices[0].InputIndex {
			t.Fatalf("decoding warning at P2 for %q: %+v", word, warnings)
		}
		if err := scheduler.Execute(testEmulatorDecision(t, scheduler, "P2")); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(selected, []string{"first", "second"}) {
		t.Fatalf("selected %v", selected)
	}
}

func TestEmulatorIndexedInputsFollowEachPartyDurablePrefix(t *testing.T) {
	var visible, consumed []string
	p1, p2, _ := streamProbeParties(t, true, emulatorStreamProbe{getMenu: func(view *EmulatorView) EmulatorMenu {
		visible = nil
		inputs := view.Inputs["P2"]
		stream := inputs.StreamAs[string]("menu")
		for word, ok := stream.Next(); ok; word, ok = stream.Next() {
			visible = append(visible, word)
		}
		for word, ok := inputs.NextAs[string]("menu"); ok; word, ok = inputs.NextAs[string]("menu") {
			consumed = append(consumed, word)
		}
		return nil
	}})
	const sid SID = "/base/joint"
	if got := p2.EmulatorInputFrontier(sid); got != 0 {
		t.Fatalf("frontier of an absent endpoint = %d", got)
	}
	setTestMenu(t, p2, "saved")
	if got := p2.EmulatorInputFrontier(sid); got != 0 {
		t.Fatalf("volatile input advanced P2's published frontier to %d", got)
	}
	testEmulatorPersist(t, p2)
	saved := len(p2.History(sid))
	if got := p2.EmulatorInputFrontier(sid); got != saved {
		t.Fatalf("P2's published frontier = %d, want %d", got, saved)
	}
	setTestMenu(t, p2, "volatile")
	setTestMenu(t, p1, "wake")
	testEmulatorPersist(t, p1)
	if !slices.Equal(visible, []string{"saved"}) {
		t.Fatalf("persisting P1 exposed P2 inputs %v", visible)
	}
	if got := p2.EmulatorInputFrontier(sid); got != saved {
		t.Fatalf("persisting P1 moved P2's published frontier to %d", got)
	}
	testEmulatorPersist(t, p2)
	if got, want := p2.EmulatorInputFrontier(sid), len(p2.History(sid)); got != want || got <= saved {
		t.Fatalf("P2's published frontier after the second input = %d, want %d", got, want)
	}
	if !slices.Equal(visible, []string{"saved", "volatile"}) {
		t.Fatalf("P2 input stream after its next persist = %v", visible)
	}
	if !slices.Equal(consumed, visible) {
		t.Fatalf("joint emulator consumed %v across persistence calls, want %v", consumed, visible)
	}
}

func TestEmulatorIndexedInputCursorsArePerSession(t *testing.T) {
	consumed := make(map[SID][]string)
	binding := NewEmulator(func() Emulator {
		return emulatorStreamProbe{getMenu: func(view *EmulatorView) EmulatorMenu {
			inputs := view.Inputs["P1"]
			for word, ok := inputs.NextAs[string]("publish"); ok; word, ok = inputs.NextAs[string]("publish") {
				consumed[view.SID] = append(consumed[view.SID], word)
			}
			return nil
		}}
	})
	library := NewLibrary()
	library.RegisterFactory("base", func() *emulatorTestApplication {
		return &emulatorTestApplication{sessions: []ID{"left", "right"}, sender: true, second: true}
	})
	library.RegisterEmulator("Joint", binding)
	p := NewParty("P1", library)
	transport := NewInMemoryTransport()
	t.Cleanup(func() { _ = transport.Close() })
	p.SetTransport(transport)
	testEmulatorStep(t, p)
	testEmulatorStep(t, p)
	for _, sid := range []SID{"/base/left", "/base/right"} {
		if !slices.Equal(consumed[sid], []string{"first", "second"}) {
			t.Fatalf("%s consumed %v", sid, consumed[sid])
		}
	}
}
