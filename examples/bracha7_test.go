package examples

import (
	"bytes"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

func TestBracha7ExampleExposesTheBroadcastAtEveryRoot(t *testing.T) {
	parties := ConstructBracha7Parties()
	if len(parties) != 7 {
		t.Fatalf("constructed %d parties, want seven", len(parties))
	}
	run := connectTestParties(t, parties)
	randomExecution(t, run, 2143, 2000)
	for _, party := range parties {
		body, available := party.Get("msg")
		if !available || !bytes.Equal(body, dissy.Body(`"hello"`)) {
			t.Fatalf("%s root msg = %s, %v", party.Me(), body, available)
		}
		if result, available := party.GetAs[bool]("result"); !available || !result {
			t.Fatalf("%s result = %v, %v", party.Me(), result, available)
		}
		if !party.Terminated("/base") {
			t.Fatalf("%s base did not terminate", party.Me())
		}
	}
}

type bracha7OutputFixture struct {
	dissy.Ports
	body dissy.Body
}

func (machine *bracha7OutputFixture) Activate(schedule *dissy.Schedule) {
	schedule.Output("msg", machine.body)
	schedule.Terminate()
}

func TestBracha7ApplicationRetainsUnexpectedOpaqueOutput(t *testing.T) {
	for _, raw := range []string{`null`, `false`, `{"message":"hello"}`, `"different"`} {
		t.Run(raw, func(t *testing.T) {
			library := dissy.NewLibrary()
			library.Register[bracha7Application]("base")
			library.RegisterFactory("Bracha7", func() *bracha7OutputFixture {
				return &bracha7OutputFixture{body: dissy.Body(raw)}
			})
			party := dissy.NewParty("P2", library)
			run := connectTestParties(t, []*dissy.Party{party})
			root := dissy.Endpoint{SID: "/base", Party: "P2"}
			mustDemoStep(t, run, root)
			mustDemoStep(t, run, dissy.Endpoint{SID: "/base/bracha1", Party: "P2"})
			mustDemoStep(t, run, root)
			body, available := party.Get("msg")
			if !available || !bytes.Equal(body, dissy.Body(raw)) {
				t.Fatalf("root changed received body %s to %s (%v)", raw, body, available)
			}
			if result, available := party.GetAs[bool]("result"); !available || result {
				t.Fatalf("unexpected output reported result = %v, %v", result, available)
			}
		})
	}
}
