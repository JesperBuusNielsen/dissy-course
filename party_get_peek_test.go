package dissy

import (
	"reflect"
	"testing"
)

func TestPartyTypedGetPeeksWithoutConsumingAndWarnsAtCurrentOutput(t *testing.T) {
	party := inputTestParty(t, t.TempDir())
	values := []Body{Body(`true`), Body(`{"not":"a boolean"}`), Body(`"not a boolean either"`), Body(`false`)}
	for _, body := range values {
		if err := party.Input("requests", body); err != nil {
			t.Fatal(err)
		}
	}
	if err := party.Step("/base"); err != nil {
		t.Fatal(err)
	}
	if _, err := party.Snapshot(); err != nil {
		t.Fatal(err)
	}
	history := party.History("/base")
	var outputIndices []int
	for index, event := range history {
		if event.isPartyOutput() && event.MID == "replies" {
			outputIndices = append(outputIndices, index)
		}
	}
	if len(outputIndices) != len(values) {
		t.Fatalf("output count = %d, want %d", len(outputIndices), len(values))
	}
	independent := party.Stream("replies")
	for index, want := range values {
		valid, expected := index == 0 || index == 3, index == 0
		for range 2 {
			if body, available := party.Get("replies"); !available || string(body) != string(want) {
				t.Fatalf("Get at %d = %s, %v; want %s", index, body, available, want)
			}
			if value, available, decoded := party.GetAsQ[bool]("replies"); value != expected || !available || decoded != valid {
				t.Fatalf("GetAsQ at %d = %v, %v, %v", index, value, available, decoded)
			}
			if value, available := party.GetAsZ[bool]("replies"); value != expected || !available {
				t.Fatalf("GetAsZ at %d = %v, %v", index, value, available)
			}
			if valid {
				if value, available := party.GetAs[bool]("replies"); value != expected || !available {
					t.Fatalf("GetAs at %d = %v, %v", index, value, available)
				}
			} else {
				func() {
					defer func() {
						if recover() == nil {
							t.Errorf("strict GetAs did not panic at malformed output %d", index)
						}
					}()
					_, _ = party.GetAs[bool]("replies")
				}()
			}
		}
		if body, available := party.Next("replies"); !available || string(body) != string(want) {
			t.Fatalf("peek advanced the cursor at %d: Next = %s, %v", index, body, available)
		}
	}
	if _, available := party.Get("replies"); available {
		t.Fatal("Get returned a consumed output")
	}
	if value, available := party.GetAs[bool]("replies"); value || available {
		t.Fatal("GetAs did not report exhaustion")
	}
	if value, available, decoded := party.GetAsQ[bool]("replies"); value || available || decoded {
		t.Fatal("GetAsQ did not report exhaustion")
	}
	if value, available := party.GetAsZ[bool]("replies"); value || available {
		t.Fatal("GetAsZ did not report exhaustion")
	}
	if first, available := independent.Next(); !available || string(first) != `true` {
		t.Fatal("default cursor reads advanced the independent cursor")
	}
	warnings := party.DecodingWarnings("/base")
	if len(warnings) != 2 {
		t.Fatalf("warnings = %+v; want one for each malformed output", warnings)
	}
	for index, warning := range warnings {
		if !warning.External || warning.HistoryIndex != outputIndices[index+1] {
			t.Fatalf("warning %d points to the wrong output: %+v", index, warning)
		}
	}
	if !reflect.DeepEqual(party.History("/base"), history) {
		t.Fatal("external peek diagnostics changed protocol history")
	}
}
