package dissy_test

import (
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

var (
	echoProtocol = dissy.MustID("Echo")
	echoID       = dissy.MustID("echo")
	requestMID   = dissy.MustID("request")
	responseMID  = dissy.MustID("response")
)

type echoParent struct {
	dissy.Ports
	initialization dissy.Once
	reply          string
}

func (machine *echoParent) Activate(schedule *dissy.Schedule) {
	if machine.initialization.First() {
		schedule.Type(echoID, echoProtocol)
		schedule.Input(echoID, requestMID, "hello")
		return
	}

	if reply, ok := machine.Outputs.GetAs[string](echoID, responseMID); ok {
		machine.reply = reply
	}
}

type echoChild struct {
	dissy.Ports
	replied     dissy.Once
	activations int
}

func (machine *echoChild) Activate(schedule *dissy.Schedule) {
	machine.activations++
	if request, ok := machine.Inputs.GetAs[string](requestMID); ok && machine.replied.First() {
		schedule.Output(responseMID, "echo: "+request)
	}
}

func TestLocalChildInputAndOutput(t *testing.T) {
	world := dissy.NewTestParties()
	library := dissy.NewLibrary()
	parent := &echoParent{}
	var child *echoChild

	library.RegisterFactory("base", func() dissy.StateMachine { return parent })
	library.RegisterFactory(echoProtocol, func() dissy.StateMachine {
		child = &echoChild{}
		return child
	})
	if err := world.AddParty(party1, library); err != nil {
		t.Fatal(err)
	}
	parentEndpoint := dissy.Endpoint{Party: party1, SID: dissy.BaseSID}
	childEndpoint := parentEndpoint.Child(echoID)

	// Type and Input are effects of the parent activation. Input constructs the
	// child and routes to it, but does not activate it.
	mustStep(t, world, parentEndpoint)
	if !world.Exists(childEndpoint) {
		t.Fatal("the first input did not lazily construct the child")
	}
	if child == nil {
		t.Fatal("the child factory was not called")
	}
	if child.activations != 0 {
		t.Fatal("routing input unexpectedly activated the child")
	}
	if input, ok := child.Inputs.GetAs[string](requestMID); !ok || input != "hello" {
		t.Fatalf("child input = %q, %v; want %q, true", input, ok, "hello")
	}
	if !world.Stepable(childEndpoint) {
		t.Fatal("input did not make the child stepable")
	}
	assertEventKinds(t, world.History(parentEndpoint),
		dissy.EventActivate, dissy.EventType, dissy.EventInput)
	assertEventKinds(t, world.History(childEndpoint), dissy.EventInput)

	typeEvent := world.History(parentEndpoint)[1]
	if typeEvent.From != parentEndpoint || typeEvent.To != childEndpoint || typeEvent.Protocol != echoProtocol {
		t.Fatalf("type event = %+v, want %s -> %s as %q", typeEvent, parentEndpoint, childEndpoint, echoProtocol)
	}

	// The parent's required post-effect activation is silent while no child
	// output exists, making it quiescent.
	mustStep(t, world, parentEndpoint)
	if world.Stepable(parentEndpoint) {
		t.Fatal("parent should be quiescent while waiting for child output")
	}

	// The child now produces an output. Routing makes the parent stepable but
	// still does not run the parent protocol.
	mustStep(t, world, childEndpoint)
	if parent.reply != "" {
		t.Fatal("routing output unexpectedly activated the parent")
	}
	if !world.Stepable(parentEndpoint) {
		t.Fatal("output did not make the parent stepable")
	}
	if output, ok := parent.Outputs.GetAs[string](echoID, responseMID); !ok || output != "echo: hello" {
		t.Fatalf("parent output = %q, %v; want %q, true", output, ok, "echo: hello")
	}

	// Because producing an output leaves the child stepable, it gets one more
	// activation. Once.First prevents a duplicate output without a separate
	// "replied = true" assignment.
	mustStep(t, world, childEndpoint)
	if world.Stepable(childEndpoint) {
		t.Fatal("child should become quiescent after its silent activation")
	}

	mustStep(t, world, parentEndpoint)
	if got, want := parent.reply, "echo: hello"; got != want {
		t.Fatalf("parent reply = %q, want %q", got, want)
	}
	if world.Stepable(parentEndpoint) {
		t.Fatal("parent should become quiescent after observing the output")
	}
	assertEventKinds(t, world.History(parentEndpoint),
		dissy.EventActivate, dissy.EventType, dissy.EventInput,
		dissy.EventActivate, dissy.EventOutput, dissy.EventActivate)
	assertEventKinds(t, world.History(childEndpoint),
		dissy.EventInput, dissy.EventActivate, dissy.EventOutput, dissy.EventActivate)
}

type typeOnly struct {
	dissy.Ports
	initialization dissy.Once
}

func (machine *typeOnly) Activate(schedule *dissy.Schedule) {
	if machine.initialization.First() {
		schedule.Type(echoID, echoProtocol)
	}
}

func TestTypeDoesNotConstructChild(t *testing.T) {
	world := dissy.NewTestParties()
	library := dissy.NewLibrary()
	created := 0
	library.Register[typeOnly]("base")
	library.RegisterFactory(echoProtocol, func() dissy.StateMachine {
		created++
		return &echoChild{}
	})
	if err := world.AddParty(party1, library); err != nil {
		t.Fatal(err)
	}
	parent := dissy.Endpoint{Party: party1, SID: dissy.BaseSID}

	mustStep(t, world, parent)
	if world.Exists(parent.Child(echoID)) || created != 0 {
		t.Fatal("Type constructed a child before its first Input")
	}
}

type inputBeforeType struct {
	dissy.Ports
	initialization dissy.Once
}

func (machine *inputBeforeType) Activate(schedule *dissy.Schedule) {
	if machine.initialization.First() {
		schedule.Input(echoID, requestMID, "hello")
		schedule.Type(echoID, echoProtocol)
	}
}

func TestTypeAndInputCallOrderWithinActivationIsIrrelevant(t *testing.T) {
	world, parent := worldWithParentAndEcho(t, &inputBeforeType{})
	child := parent.Child(echoID)
	mustStep(t, world, parent)
	if !world.Exists(child) || !world.Stepable(child) {
		t.Fatal("Input followed by Type in one activation did not create a stepable child")
	}
	assertEventKinds(t, world.History(parent),
		dissy.EventActivate, dissy.EventInput, dissy.EventType)
}

type effectsInProductionOrder struct {
	dissy.Ports
	started dissy.Once
}

func (machine *effectsInProductionOrder) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("first", echoProtocol)
		schedule.Input("first", "one", "1")
		schedule.Type("second", echoProtocol)
		schedule.Input("second", "two", "2")
	}
}

func TestHistoryPreservesEffectProductionOrder(t *testing.T) {
	world, parent := worldWithParentAndEcho(t, &effectsInProductionOrder{})
	mustStep(t, world, parent)
	history := world.History(parent)
	want := []struct {
		kind dissy.EventKind
		mid  dissy.ID
	}{
		{kind: dissy.EventActivate},
		{kind: dissy.EventType},
		{kind: dissy.EventInput, mid: "one"},
		{kind: dissy.EventType},
		{kind: dissy.EventInput, mid: "two"},
	}
	if len(history) != len(want) {
		t.Fatalf("history has %d events, want %d: %+v", len(history), len(want), history)
	}
	for index, expected := range want {
		if history[index].Kind != expected.kind || history[index].MID != expected.mid {
			t.Fatalf("history[%d] = %+v, want kind %q and MID %q", index, history[index], expected.kind, expected.mid)
		}
	}
}

type inputWithoutType struct {
	dissy.Ports
}

func (machine *inputWithoutType) Activate(schedule *dissy.Schedule) {
	schedule.Input(echoID, requestMID, "hello")
}

func TestInputRequiresType(t *testing.T) {
	world := dissy.NewTestParties()
	library := dissy.NewLibrary()
	library.Register[inputWithoutType]("base")
	if err := world.AddParty(party1, library); err != nil {
		t.Fatal(err)
	}
	parent := dissy.Endpoint{Party: party1, SID: dissy.BaseSID}
	assertViolation(t, func() { _ = world.Step(parent) })
	if !world.Failed(parent) {
		t.Fatal("input to an untyped child did not fail the parent execution")
	}
}

type typesUnknownProtocol struct {
	dissy.Ports
}

func (machine *typesUnknownProtocol) Activate(schedule *dissy.Schedule) {
	schedule.Type(echoID, dissy.MustID("Missing"))
}

func TestTypeRequiresRegisteredProtocol(t *testing.T) {
	world := dissy.NewTestParties()
	library := dissy.NewLibrary()
	library.Register[typesUnknownProtocol]("base")
	if err := world.AddParty(party1, library); err != nil {
		t.Fatal(err)
	}
	parent := dissy.Endpoint{Party: party1, SID: dissy.BaseSID}
	assertViolation(t, func() { _ = world.Step(parent) })
	if !world.Failed(parent) {
		t.Fatal("typing an unregistered protocol did not fail the parent execution")
	}
}

type repeatsType struct {
	dissy.Ports
}

func (machine *repeatsType) Activate(schedule *dissy.Schedule) {
	schedule.Type(echoID, echoProtocol)
}

func TestTypeIsStrictlyAtMostOnce(t *testing.T) {
	world, parent := worldWithParentAndEcho(t, &repeatsType{})
	mustStep(t, world, parent)
	assertViolation(t, func() { _ = world.Step(parent) })
	if !world.Failed(parent) {
		t.Fatal("repeated Type did not fail the parent execution")
	}
}

type repeatsInput struct {
	dissy.Ports
	initialization dissy.Once
}

func (machine *repeatsInput) Activate(schedule *dissy.Schedule) {
	if machine.initialization.First() {
		schedule.Type(echoID, echoProtocol)
	}
	schedule.Input(echoID, requestMID, "hello")
}

func TestRepeatedInputAppendsToTypedStream(t *testing.T) {
	world := dissy.NewTestParties()
	library := dissy.NewLibrary()
	var child *echoChild
	library.Register[repeatsInput]("base")
	library.RegisterFactory(echoProtocol, func() dissy.StateMachine {
		child = &echoChild{}
		return child
	})
	if err := world.AddParty(party1, library); err != nil {
		t.Fatal(err)
	}
	parent := dissy.Endpoint{Party: party1, SID: dissy.BaseSID}

	mustStep(t, world, parent)
	mustStep(t, world, parent)
	if got, ok := child.Inputs.GetAs[string](requestMID); !ok || got != "hello" {
		t.Fatalf("first input = %q, %v; want hello, true", got, ok)
	}
	stream := child.Inputs.StreamAs[string](requestMID)
	for index, want := range []string{"hello", "hello"} {
		if got, ok := stream.Next(); !ok || got != want {
			t.Fatalf("stream input %d = %q, %v; want %q, true", index, got, ok, want)
		}
	}
	if _, ok := stream.Next(); ok {
		t.Fatal("input stream contained an unexpected third value")
	}
	assertEventKinds(t, world.History(parent.Child(echoID)), dissy.EventInput, dissy.EventInput)
}

type numberedInputs struct {
	dissy.Ports
	next int
}

func (machine *numberedInputs) Activate(schedule *dissy.Schedule) {
	if machine.next == 0 {
		schedule.Type(echoID, echoProtocol)
	}
	machine.next++
	schedule.Input(echoID, requestMID, machine.next)
}

func TestInputNextSharesPersistentDefaultCursorWhileStreamIsIndependent(t *testing.T) {
	world := dissy.NewTestParties()
	library := dissy.NewLibrary()
	var child *echoChild
	library.Register[numberedInputs]("base")
	library.RegisterFactory(echoProtocol, func() dissy.StateMachine {
		child = &echoChild{}
		return child
	})
	if err := world.AddParty(party1, library); err != nil {
		t.Fatal(err)
	}
	parent := dissy.Endpoint{Party: party1, SID: dissy.BaseSID}

	mustStep(t, world, parent)
	copied := child.Inputs
	if got, ok := child.Inputs.NextAs[int](requestMID); !ok || got != 1 {
		t.Fatalf("first default input = %d, %v; want 1, true", got, ok)
	}
	fresh := copied.StreamAs[int](requestMID)
	if got, ok := fresh.Next(); !ok || got != 1 {
		t.Fatalf("fresh input cursor starts at %d, %v; want 1, true", got, ok)
	}

	mustStep(t, world, parent)
	if got, ok := copied.Next(requestMID); !ok || string(got) != `2` {
		t.Fatalf("second default input = %s, %v; want 2, true", got, ok)
	}
	if _, ok := child.Inputs.NextAs[int](requestMID); ok {
		t.Fatal("copied Inputs values did not share their default cursor")
	}
	if got, ok := fresh.Next(); !ok || got != 2 {
		t.Fatalf("independent input cursor continued with %d, %v; want 2, true", got, ok)
	}
	if got, ok := child.Inputs.StreamAs[int](requestMID).Next(); !ok || got != 1 {
		t.Fatalf("new input cursor starts at %d, %v; want 1, true", got, ok)
	}

	mustStep(t, world, parent)
	if got, ok := child.Inputs.NextAs[int](requestMID); !ok || got != 3 {
		t.Fatalf("default input after an empty read = %d, %v; want 3, true", got, ok)
	}
	if got, ok := fresh.Next(); !ok || got != 3 {
		t.Fatalf("independent input cursor did not observe append: %d, %v; want 3, true", got, ok)
	}
}

type orderedInputBurst struct {
	dissy.Ports
	started dissy.Once
}

func (machine *orderedInputBurst) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type(echoID, echoProtocol)
		schedule.Input(echoID, requestMID, "zulu")
		schedule.Input(echoID, requestMID, "alpha")
		schedule.Input(echoID, requestMID, "mike")
	}
}

func TestInputStreamPreservesProductionOrderWithinActivation(t *testing.T) {
	world := dissy.NewTestParties()
	library := dissy.NewLibrary()
	var child *echoChild
	library.Register[orderedInputBurst]("base")
	library.RegisterFactory(echoProtocol, func() dissy.StateMachine {
		child = &echoChild{}
		return child
	})
	if err := world.AddParty(party1, library); err != nil {
		t.Fatal(err)
	}
	parent := dissy.Endpoint{Party: party1, SID: dissy.BaseSID}

	mustStep(t, world, parent)
	stream := child.Inputs.StreamAs[string](requestMID)
	for index, want := range []string{"zulu", "alpha", "mike"} {
		if got, ok := stream.Next(); !ok || got != want {
			t.Fatalf("stream input %d = %q, %v; want %q, true", index, got, ok, want)
		}
	}
}

type heterogeneousInputStream struct {
	dissy.Ports
	activations int
	body        dissy.Body
}

func (machine *heterogeneousInputStream) Activate(schedule *dissy.Schedule) {
	if machine.activations == 0 {
		schedule.Type(echoID, echoProtocol)
		machine.body = dissy.Body(`{"value":1}`)
		schedule.Input(echoID, requestMID, machine.body)
		machine.body[len(machine.body)-2] = '9'
	} else {
		schedule.Input(echoID, requestMID, 2)
	}
	machine.activations++
}

func TestInputStreamCarriesHeterogeneousJSONInFIFOOrder(t *testing.T) {
	world := dissy.NewTestParties()
	library := dissy.NewLibrary()
	producer := &heterogeneousInputStream{}
	var child *echoChild
	library.RegisterFactory("base", func() dissy.StateMachine { return producer })
	library.RegisterFactory(echoProtocol, func() dissy.StateMachine {
		child = &echoChild{}
		return child
	})
	if err := world.AddParty(party1, library); err != nil {
		t.Fatal(err)
	}
	parent := dissy.Endpoint{Party: party1, SID: dissy.BaseSID}

	mustStep(t, world, parent)
	mustStep(t, world, parent)
	if world.Failed(parent) {
		t.Fatal("heterogeneous input stream failed its producer")
	}

	first, ok := child.Inputs.Get(requestMID)
	if !ok || string(first) != `{"value":1}` {
		t.Fatalf("first input = %s, %v; want opaque object, true", first, ok)
	}
	first[0] = '['
	if again, ok := child.Inputs.Get(requestMID); !ok || string(again) != `{"value":1}` {
		t.Fatalf("mutating Get result changed stored input to %s, %v", again, ok)
	}
	if decoded, ok := child.Inputs.GetAs[map[string]int](requestMID); !ok || decoded["value"] != 1 {
		t.Fatalf("GetAs input = %v, %v; want value 1", decoded, ok)
	}

	raw := child.Inputs.Stream(requestMID)
	for index, want := range []string{`{"value":1}`, `2`} {
		got, ok := raw.Next()
		if !ok || string(got) != want {
			t.Fatalf("opaque input %d = %s, %v; want %s, true", index, got, ok, want)
		}
		got[0] = 'x'
	}
	if _, ok := raw.Next(); ok {
		t.Fatal("input stream contained an unexpected third value")
	}
	if again, ok := child.Inputs.Get(requestMID); !ok || string(again) != `{"value":1}` {
		t.Fatalf("mutating Stream result changed stored input to %s, %v", again, ok)
	}

	typed := child.Inputs.StreamAs[any](requestMID)
	if got, ok := typed.Next(); !ok {
		t.Fatal("typed input stream omitted its first value")
	} else if object, ok := got.(map[string]any); !ok || object["value"] != float64(1) {
		t.Fatalf("typed first input = %#v; want object with value 1", got)
	}
	if got, ok := typed.Next(); !ok || got != float64(2) {
		t.Fatalf("typed second input = %#v, %v; want 2, true", got, ok)
	}
}

type repeatsOutput struct {
	dissy.Ports
}

func (machine *repeatsOutput) Activate(schedule *dissy.Schedule) {
	schedule.Output(responseMID, "again")
}

func TestRepeatedOutputAppendsToTypedStream(t *testing.T) {
	world := dissy.NewTestParties()
	library := dissy.NewLibrary()
	parentMachine := &outputViewMachine{}
	library.RegisterFactory("base", func() dissy.StateMachine { return parentMachine })
	library.RegisterFactory(echoProtocol, func() dissy.StateMachine { return &repeatsOutput{} })
	if err := world.AddParty(party1, library); err != nil {
		t.Fatal(err)
	}
	parent := dissy.Endpoint{Party: party1, SID: dissy.BaseSID}
	child := parent.Child(echoID)
	mustStep(t, world, parent)
	mustStep(t, world, child)
	mustStep(t, world, child)
	if got, ok := parentMachine.Outputs.GetAs[string](echoID, responseMID); !ok || got != "again" {
		t.Fatalf("first output = %q, %v; want again, true", got, ok)
	}
	stream := parentMachine.Outputs.StreamAs[string](echoID, responseMID)
	for index := range 2 {
		if got, ok := stream.Next(); !ok || got != "again" {
			t.Fatalf("stream output %d = %q, %v; want again, true", index, got, ok)
		}
	}
	if _, ok := stream.Next(); ok {
		t.Fatal("output stream contained an unexpected third value")
	}
	assertEventKinds(t, world.History(parent),
		dissy.EventActivate, dissy.EventType, dissy.EventInput,
		dissy.EventOutput, dissy.EventOutput)
}

type numberedOutputs struct {
	dissy.Ports
	next int
}

func (machine *numberedOutputs) Activate(schedule *dissy.Schedule) {
	machine.next++
	schedule.Output(responseMID, machine.next)
}

func TestOutputNextSharesPersistentDefaultCursorWhileStreamIsIndependent(t *testing.T) {
	world := dissy.NewTestParties()
	library := dissy.NewLibrary()
	parentMachine := &outputViewMachine{}
	library.RegisterFactory("base", func() dissy.StateMachine { return parentMachine })
	library.RegisterFactory(echoProtocol, func() dissy.StateMachine { return &numberedOutputs{} })
	if err := world.AddParty(party1, library); err != nil {
		t.Fatal(err)
	}
	parent := dissy.Endpoint{Party: party1, SID: dissy.BaseSID}
	child := parent.Child(echoID)

	mustStep(t, world, parent)
	mustStep(t, world, child)
	copied := parentMachine.Outputs
	if got, ok := parentMachine.Outputs.NextAs[int](echoID, responseMID); !ok || got != 1 {
		t.Fatalf("first default output = %d, %v; want 1, true", got, ok)
	}
	fresh := copied.StreamAs[int](echoID, responseMID)
	if got, ok := fresh.Next(); !ok || got != 1 {
		t.Fatalf("fresh output cursor starts at %d, %v; want 1, true", got, ok)
	}

	mustStep(t, world, child)
	if got, ok := copied.Next(echoID, responseMID); !ok || string(got) != `2` {
		t.Fatalf("second default output = %s, %v; want 2, true", got, ok)
	}
	if _, ok := parentMachine.Outputs.NextAs[int](echoID, responseMID); ok {
		t.Fatal("copied Outputs values did not share their default cursor")
	}
	if got, ok := fresh.Next(); !ok || got != 2 {
		t.Fatalf("independent output cursor continued with %d, %v; want 2, true", got, ok)
	}
	if got, ok := parentMachine.Outputs.StreamAs[int](echoID, responseMID).Next(); !ok || got != 1 {
		t.Fatalf("new output cursor starts at %d, %v; want 1, true", got, ok)
	}

	mustStep(t, world, child)
	if got, ok := parentMachine.Outputs.NextAs[int](echoID, responseMID); !ok || got != 3 {
		t.Fatalf("default output after an empty read = %d, %v; want 3, true", got, ok)
	}
	if got, ok := fresh.Next(); !ok || got != 3 {
		t.Fatalf("independent output cursor did not observe append: %d, %v; want 3, true", got, ok)
	}
}

type heterogeneousOutputStream struct {
	dissy.Ports
	activations int
	body        dissy.Body
}

func (machine *heterogeneousOutputStream) Activate(schedule *dissy.Schedule) {
	if machine.activations == 0 {
		machine.body = dissy.Body(`{"value":1}`)
		schedule.Output(responseMID, machine.body)
		machine.body[len(machine.body)-2] = '9'
	} else {
		schedule.Output(responseMID, 2)
	}
	machine.activations++
}

func TestOutputStreamCarriesHeterogeneousJSONInFIFOOrder(t *testing.T) {
	world := dissy.NewTestParties()
	library := dissy.NewLibrary()
	parentMachine := &outputViewMachine{}
	library.RegisterFactory("base", func() dissy.StateMachine { return parentMachine })
	library.RegisterFactory(echoProtocol, func() dissy.StateMachine { return &heterogeneousOutputStream{} })
	if err := world.AddParty(party1, library); err != nil {
		t.Fatal(err)
	}
	parent := dissy.Endpoint{Party: party1, SID: dissy.BaseSID}

	mustStep(t, world, parent)
	child := parent.Child(echoID)
	mustStep(t, world, child)
	mustStep(t, world, child)
	if world.Failed(child) {
		t.Fatal("heterogeneous output stream failed its producer")
	}

	first, ok := parentMachine.Outputs.Get(echoID, responseMID)
	if !ok || string(first) != `{"value":1}` {
		t.Fatalf("first output = %s, %v; want opaque object, true", first, ok)
	}
	first[0] = '['
	if again, ok := parentMachine.Outputs.Get(echoID, responseMID); !ok || string(again) != `{"value":1}` {
		t.Fatalf("mutating Get result changed stored output to %s, %v", again, ok)
	}
	if decoded, ok := parentMachine.Outputs.GetAs[map[string]int](echoID, responseMID); !ok || decoded["value"] != 1 {
		t.Fatalf("GetAs output = %v, %v; want value 1", decoded, ok)
	}

	raw := parentMachine.Outputs.Stream(echoID, responseMID)
	for index, want := range []string{`{"value":1}`, `2`} {
		got, ok := raw.Next()
		if !ok || string(got) != want {
			t.Fatalf("opaque output %d = %s, %v; want %s, true", index, got, ok, want)
		}
		got[0] = 'x'
	}
	if _, ok := raw.Next(); ok {
		t.Fatal("output stream contained an unexpected third value")
	}
	if again, ok := parentMachine.Outputs.Get(echoID, responseMID); !ok || string(again) != `{"value":1}` {
		t.Fatalf("mutating Stream result changed stored output to %s, %v", again, ok)
	}

	typed := parentMachine.Outputs.StreamAs[any](echoID, responseMID)
	if got, ok := typed.Next(); !ok {
		t.Fatal("typed output stream omitted its first value")
	} else if object, ok := got.(map[string]any); !ok || object["value"] != float64(1) {
		t.Fatalf("typed first output = %#v; want object with value 1", got)
	}
	if got, ok := typed.Next(); !ok || got != float64(2) {
		t.Fatalf("typed second output = %#v, %v; want 2, true", got, ok)
	}
}

// outputViewMachine exposes the bound framework view used by this test while
// retaining the deliberately repetitive child protocol above.
type outputViewMachine struct {
	dissy.Ports
	initialization dissy.Once
}

func (machine *outputViewMachine) Activate(schedule *dissy.Schedule) {
	if machine.initialization.First() {
		schedule.Type(echoID, echoProtocol)
		schedule.Input(echoID, requestMID, "start")
	}
}

type rootOutput struct {
	dissy.Ports
}

func (machine *rootOutput) Activate(schedule *dissy.Schedule) {
	schedule.Output(responseMID, "result")
}

func TestRootOutputIsAnEffectWithoutActorIngress(t *testing.T) {
	world := dissy.NewTestParties()
	library := dissy.NewLibrary()
	library.Register[rootOutput]("base")
	if err := world.AddParty(party1, library); err != nil {
		t.Fatal(err)
	}
	parent := dissy.Endpoint{Party: party1, SID: dissy.BaseSID}
	if err := world.Step(parent); err != nil {
		t.Fatal(err)
	}
	history := world.History(parent)
	if len(history) != 2 || history[1].Kind != dissy.EventOutput || history[1].To != (dissy.Endpoint{Party: party1}) {
		t.Fatalf("root output history = %+v, want activation and one Party output", history)
	}
	if world.Failed(parent) || !world.Stepable(parent) {
		t.Fatal("root output did not leave its Actor stepable")
	}
}

func TestOnceFirst(t *testing.T) {
	var once dissy.Once
	if !once.First() {
		t.Fatal("first call returned false")
	}
	if once.First() {
		t.Fatal("second call returned true")
	}
}

func worldWithParentAndEcho(t *testing.T, parent dissy.StateMachine) (*dissy.TestParties, dissy.Endpoint) {
	t.Helper()
	world := dissy.NewTestParties()
	library := dissy.NewLibrary()
	library.RegisterFactory("base", func() dissy.StateMachine { return parent })
	library.RegisterFactory(echoProtocol, func() dissy.StateMachine { return &echoChild{} })
	if err := world.AddParty(party1, library); err != nil {
		t.Fatal(err)
	}
	endpoint := dissy.Endpoint{Party: party1, SID: dissy.BaseSID}
	return world, endpoint
}

func assertEventKinds(t *testing.T, events []dissy.Event, want ...dissy.EventKind) {
	t.Helper()
	if len(events) != len(want) {
		t.Fatalf("history has %d events, want %d: %+v", len(events), len(want), events)
	}
	for index, kind := range want {
		if events[index].Kind != kind {
			t.Fatalf("history[%d].Kind = %q, want %q", index, events[index].Kind, kind)
		}
	}
}
