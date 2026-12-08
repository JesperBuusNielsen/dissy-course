package util_test

import (
	"context"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

type oneValueParent struct {
	dissy.Ports
	started dissy.Once
}

func (machine *oneValueParent) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("child", "oneValueChild")
		for n := 1; n <= 3; n++ {
			schedule.Input("child", "values", n)
		}
	}
	for n := range util.Outputs[int](machine.Outputs, "child", "values") {
		schedule.Output("values", n)
		break
	}
}

type oneValueChild struct{ dissy.Ports }

func (machine *oneValueChild) Activate(schedule *dissy.Schedule) {
	for n := range util.Inputs[int](machine.Inputs, "values") {
		schedule.Output("values", n)
		break
	}
}

func TestStreamRangesResumeAfterBreakAcrossActivations(t *testing.T) {
	library := dissy.NewLibrary()
	library.Register[oneValueParent]("base")
	library.Register[oneValueChild]()
	party := dissy.NewParty("P1", library)
	party.SetTransport(dissy.NewInMemoryTransport())
	scheduler := dissy.NewFIFOScheduler()
	scheduler.Attach(party)
	if err := scheduler.RunUntilIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	for want := 1; want <= 3; want++ {
		if got, ok := party.NextAs[int]("values"); !ok || got != want {
			t.Fatalf("stream value = %d, %v; want %d", got, ok, want)
		}
	}
	if _, ok := party.Next("values"); ok {
		t.Fatal("iterator restarted instead of sharing the stream cursor")
	}
}
