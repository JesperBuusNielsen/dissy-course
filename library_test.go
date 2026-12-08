package dissy

import (
	"strings"
	"testing"
)

type registrationMachine struct {
	Ports
	value int
}

func (*registrationMachine) Activate(*Schedule) {}

type registrationÅ struct{ registrationMachine }

func TestLibraryRegisterDefaultNameAndFreshInstances(t *testing.T) {
	library := NewLibrary()
	library.Register[registrationMachine]()
	first, err := library.newStateMachine("registrationMachine")
	if err != nil {
		t.Fatal(err)
	}
	second, err := library.newStateMachine("registrationMachine")
	if err != nil {
		t.Fatal(err)
	}
	firstMachine := first.(*registrationMachine)
	secondMachine := second.(*registrationMachine)
	firstMachine.value = 7
	if firstMachine == secondMachine || secondMachine.value != 0 {
		t.Fatal("Actors must receive separate, freshly allocated StateMachines")
	}
}

func TestLibraryRegisterAlias(t *testing.T) {
	library := NewLibrary()
	library.Register[registrationMachine]("Sender")
	if !library.has("Sender") || library.has("registrationMachine") {
		t.Fatal("an explicit protocol ID must replace the default name")
	}
	if _, err := library.newStateMachine("Sender"); err != nil {
		t.Fatal(err)
	}
}

func TestLibraryRegisterRejectsInvalidNames(t *testing.T) {
	for _, name := range []ID{"", "not-valid", "with space", "Å"} {
		t.Run(string(name), func(t *testing.T) {
			if err := setupError(func() { NewLibrary().Register[registrationMachine](name) }); err == nil {
				t.Fatalf("accepted invalid protocol ID %q", name)
			}
		})
	}
	if err := setupError(func() { NewLibrary().Register[registrationMachine]("First", "Second") }); err == nil {
		t.Fatal("accepted multiple protocol IDs")
	}
	if err := setupError(func() { NewLibrary().Register[registrationÅ]() }); err == nil {
		t.Fatal("accepted a default Go type name that is not a DISSY ID")
	}
	NewLibrary().Register[registrationÅ]("ValidAlias")
}

func TestLibraryRegistrationKeepsOwnershipRules(t *testing.T) {
	library := NewLibrary()
	library.Register[registrationMachine]()
	if err := setupError(func() { library.Register[registrationMachine]() }); err == nil {
		t.Fatal("accepted a duplicate protocol ID")
	}
	library.Register[registrationMachine]("base")
	NewParty("Party", library)
	if err := setupError(func() { library.Register[registrationMachine]("Later") }); err == nil {
		t.Fatal("accepted registration after attachment to a Party")
	}
	var missing *Library
	if err := setupError(func() { missing.Register[registrationMachine]() }); err == nil {
		t.Fatal("accepted registration on a nil Library")
	}
}

func TestLibraryRegisterFactoryIsTypedAndLazy(t *testing.T) {
	library := NewLibrary()
	constructed := 0
	factory := func() *registrationMachine {
		constructed++
		return &registrationMachine{value: 42}
	}
	library.RegisterFactory("Configured", factory)
	if constructed != 0 {
		t.Fatal("registration invoked the constructor")
	}
	first, err := library.newStateMachine("Configured")
	if err != nil {
		t.Fatal(err)
	}
	second, err := library.newStateMachine("Configured")
	if err != nil {
		t.Fatal(err)
	}
	if constructed != 2 || first == second || first.(*registrationMachine).value != 42 {
		t.Fatal("each Actor must get a fresh configured StateMachine from the constructor")
	}
}

func TestLibraryRegisterFactoryRejectsNil(t *testing.T) {
	library := NewLibrary()
	var absent func() *registrationMachine
	if err := setupError(func() { library.RegisterFactory("Absent", absent) }); err == nil {
		t.Fatal("accepted a nil constructor")
	}
	library.RegisterFactory("NilResult", func() *registrationMachine { return nil })
	if _, err := library.newStateMachine("NilResult"); err == nil || !strings.Contains(err.Error(), "returned nil") {
		t.Fatalf("nil constructor result: %v", err)
	}
}
