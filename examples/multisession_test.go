package examples

import (
	"fmt"
	"slices"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

func TestMultisessionUnderVariedSchedules(t *testing.T) {
	for seed := int64(0); seed < 100; seed++ {
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) {
			parties := ConstructMultisessionParties()

			run := connectTestParties(t, parties)
			randomExecution(t, run, seed, 100)
			want := map[dissy.ID]map[dissy.ID]string{
				"party1": {"session1": "ack red", "session2": "ack blue"},
				"party2": {"session1": "red", "session2": "blue"},
			}
			for _, party := range parties {
				for session, value := range want[party.Me()] {
					if got := outputString(t, party, session, "result"); got != value {
						t.Fatalf("%s %s result = %q, want %q", party.Me(), session, got, value)
					}
				}
				for _, endpoint := range party.Endpoints() {
					if !party.Terminated(endpoint.SID) || party.Stepable(endpoint.SID) {
						t.Fatalf("%s did not terminate", endpoint)
					}
				}
			}
			if got := run.Deliverable(); len(got) != 0 {
				t.Fatalf("completed execution still has deliverable messages: %v", got)
			}
		})
	}
}

func TestSameMessageIDsAreScopedByChildSID(t *testing.T) {
	parties := ConstructMultisessionParties()

	run := connectTestParties(t, parties)
	for _, party := range parties {
		mustDemoStep(t, run, dissy.Endpoint{Party: party.Me(), SID: "/base"})
	}
	for _, session := range []dissy.ID{"session1", "session2"} {
		for _, id := range []dissy.ID{"party2", "party1"} {
			mustDemoStep(t, run, dissy.Endpoint{Party: id, SID: dissy.BaseSID.Child(session)})
		}
	}
	got := run.Deliverable()
	want := []dissy.MessageKey{
		{SID: "/base/session1", From: "party1", To: "party2", MID: "message"},
		{SID: "/base/session2", From: "party1", To: "party2", MID: "message"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("deliverable = %v, want %v", got, want)
	}
}
