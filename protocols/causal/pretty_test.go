package causal

import (
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/clocked"
)

func TestStampedMessagePretty(t *testing.T) {
	clock := clocked.Clock{"P4": 4, "P2": 0, "P3": 1, "P1": 3}
	for _, test := range []struct{ body, want string }{
		{`"m1"`, `(P1:3, P3:1, P4:4) m1`},
		{`{"value": 7}`, `(P1:3, P3:1, P4:4) {"value":7}`},
		{`null`, `(P1:3, P3:1, P4:4) null`},
		{`false`, `(P1:3, P3:1, P4:4) false`},
	} {
		message := StampedMessage{VC: clock, Body: dissy.Body(test.body)}
		if got := message.Pretty(); got != test.want {
			t.Errorf("Pretty(%s) = %q, want %q", test.body, got, test.want)
		}
	}
	if len(clock) != 4 || clock["P2"] != 0 {
		t.Fatal("pretty printing changed clock")
	}
}
