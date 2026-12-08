package util_test

import (
	"crypto/rand"
	"reflect"
	"slices"
	"testing"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

type choiceSample struct {
	Times [2]time.Time
	Bits  [2]util.Bit
}

type choiceHelperMachine struct {
	dissy.Ports
	seedTimes bool
}

var oldChoiceTime = time.Date(2001, time.February, 3, 4, 5, 6, 789, time.UTC)

func (machine *choiceHelperMachine) Activate(schedule *dissy.Schedule) {
	var sample choiceSample
	for i, cid := range []dissy.ID{"nowUTC", "secondTime"} {
		if machine.seedTimes {
			sample.Times[i] = schedule.Choice(cid, func() time.Time {
				return oldChoiceTime.Add(time.Duration(i) * time.Hour)
			})
		} else if i == 0 {
			sample.Times[i] = util.NowUTC(schedule)
		} else {
			sample.Times[i] = util.NowUTC(schedule, cid)
		}
	}
	sample.Bits[0] = util.RandomBit(schedule)
	sample.Bits[1] = util.RandomBit(schedule, "secondBit")
	schedule.Output("sample", sample)
	schedule.Terminate()
}

// A deterministic test source checks both bit values and detects any entropy
// reads during replay. These tests must not run in parallel while it is installed.
type choiceEntropy struct{ reads int }

func (source *choiceEntropy) Read(data []byte) (int, error) {
	for i := range data {
		data[i] = byte(2 + source.reads%2)
		source.reads++
	}
	return len(data), nil
}

func TestChoiceHelpersPersistAndReplayWithoutFreshSources(t *testing.T) {
	for _, seeded := range []bool{false, true} {
		name := "live clock"
		if seeded {
			name = "historical recorded clock"
		}
		t.Run(name, func(t *testing.T) {
			originalReader := rand.Reader
			source := &choiceEntropy{}
			rand.Reader = source
			t.Cleanup(func() { rand.Reader = originalReader })
			directory := t.TempDir()
			makeParty := func(seed bool) (*dissy.Party, *dissy.Persist) {
				library := dissy.NewLibrary()
				library.RegisterFactory("base", func() *choiceHelperMachine {
					return &choiceHelperMachine{seedTimes: seed}
				})
				party := dissy.NewParty("P1", library)
				party.SetTransport(dissy.NewInMemoryTransport())
				persist, err := dissy.NewPersist(directory)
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
				return party, persist
			}
			party, persist := makeParty(seeded)
			before := time.Now().UTC()
			if err := party.Step("/base"); err != nil {
				t.Fatal(err)
			}
			after := time.Now().UTC()
			if _, err := party.Snapshot(); err != nil {
				t.Fatal(err)
			}
			want, ok := party.GetAs[choiceSample]("sample")
			if !ok || want.Bits != [2]util.Bit{0, 1} || source.reads != 2 {
				t.Fatalf("sample = %+v, available %v, entropy bytes %d", want, ok, source.reads)
			}
			for i, stamp := range want.Times {
				if stamp.Location() != time.UTC || stamp.IsZero() {
					t.Fatalf("timestamp is not a nonzero UTC time: %v", stamp)
				}
				if seeded {
					if !stamp.Equal(oldChoiceTime.Add(time.Duration(i) * time.Hour)) {
						t.Fatalf("seeded timestamp = %v", stamp)
					}
				} else if stamp.Before(before) || stamp.After(after) {
					t.Fatalf("timestamp %v outside activation [%v, %v]", stamp, before, after)
				}
			}
			history := party.History("/base")
			var ids []dissy.ID
			for _, event := range history {
				if event.Kind == dissy.EventChoice {
					ids = append(ids, event.CID)
					if event.CID == "randomBit" && string(event.Body) != "0" || event.CID == "secondBit" && string(event.Body) != "1" {
						t.Fatalf("coin history contains a non-numeric bit: %s", event.Body)
					}
				}
			}
			if !slices.Equal(ids, []dissy.ID{"nowUTC", "secondTime", "randomBit", "secondBit"}) {
				t.Fatalf("choice IDs = %v", ids)
			}
			if err := persist.Close(); err != nil {
				t.Fatal(err)
			}
			restored, _ := makeParty(false)
			if _, err := restored.Restore(); err != nil {
				t.Fatal(err)
			}
			got, ok := restored.GetAs[choiceSample]("sample")
			if !ok || got != want || source.reads != 2 {
				t.Fatalf("replayed sample = %+v, want %+v; entropy bytes %d", got, want, source.reads)
			}
			if !reflect.DeepEqual(restored.History("/base"), history) {
				t.Fatal("replay changed the recorded history")
			}
		})
	}
}

type invalidHelperMachine struct {
	dissy.Ports
	choose func(*dissy.Schedule)
}

func (machine *invalidHelperMachine) Activate(schedule *dissy.Schedule) {
	machine.choose(schedule)
}

func TestChoiceHelpersKeepChoiceIDChecks(t *testing.T) {
	for name, choose := range map[string]func(*dissy.Schedule){
		"duplicate clock": func(s *dissy.Schedule) { util.NowUTC(s); util.NowUTC(s) },
		"duplicate coin":  func(s *dissy.Schedule) { util.RandomBit(s); util.RandomBit(s) },
		"shared namespace": func(s *dissy.Schedule) {
			_ = s.Choice("randomBit", func() util.Bit { return 0 })
			util.RandomBit(s)
		},
		"too many IDs": func(s *dissy.Schedule) { util.NowUTC(s, "first", "second") },
	} {
		t.Run(name, func(t *testing.T) {
			library := dissy.NewLibrary()
			library.RegisterFactory("base", func() *invalidHelperMachine {
				return &invalidHelperMachine{choose: choose}
			})
			party := dissy.NewParty("P1", library)
			party.SetTransport(dissy.NewInMemoryTransport())
			defer func() {
				if _, ok := recover().(dissy.Violation); !ok {
					t.Error("invalid helper call did not panic with a Violation")
				}
				if len(party.History("/base")) != 0 {
					t.Error("failed activation committed partial choice records")
				}
			}()
			_ = party.Step("/base")
		})
	}
}
