package dissy

import (
	"fmt"
	"reflect"
	"sync"
)

// Factory constructs the private protocol state of one new actor. The Library
// invokes it again for another session or when rebuilding an actor from history.
type Factory func() StateMachine

// Library maps protocol names to factories. A separate Library belongs to each
// party, so different parties may use different implementations of one name.
type Library struct {
	mu        sync.RWMutex
	factories map[ID]Factory
	emulators map[ID]*EmulatorBinding
	frozen    bool
	// Set when the party attaches its library, binding local factories and
	// freezing further registrations.
	owner ID
}

// NewLibrary creates the table in which a launcher registers one party's
// implementation of each protocol, including the entry point "base".
func NewLibrary() *Library {
	return &Library{factories: make(map[ID]Factory), emulators: make(map[ID]*EmulatorBinding)}
}

// Register registers a StateMachine struct whose zero value is ready to use.
// Each Actor gets a fresh *T, constructed only when that Actor is created.
// The default protocol ID is T's Go type name; one explicit ID overrides it.
// A library accepts registrations only until it is attached to a party.
// Invalid registration is a programming error and panics with its error value.
func (library *Library) Register[T any, P interface {
	*T
	StateMachine
}](names ...ID) {
	if len(names) > 1 {
		panic(fmt.Errorf("Register accepts at most one protocol ID"))
	}
	typeOf := reflect.TypeFor[T]()
	if typeOf.Kind() != reflect.Struct {
		panic(fmt.Errorf("Register requires a StateMachine struct, got %v", typeOf))
	}
	protocol := ID(typeOf.Name())
	if len(names) == 1 {
		protocol = names[0]
	}
	panicOnError(library.register(protocol, func() StateMachine { return P(new(T)) }))
}

// RegisterFactory associates a protocol ID with a constructor. The constructor
// must return a fresh StateMachine each time; registration itself never calls it.
// Use this form when a StateMachine needs configuration or initialization.
// Invalid registration panics; the constructor is still invoked lazily.
func (library *Library) RegisterFactory[T StateMachine](protocol ID, factory func() T) {
	if factory == nil {
		panicOnError(library.register(protocol, nil))
		return
	}
	panicOnError(library.register(protocol, func() StateMachine { return factory() }))
}

// register checks uniqueness across ordinary implementations and emulators before
// installing the constructor.
func (library *Library) register(protocol ID, factory Factory) error {
	if library == nil {
		return fmt.Errorf("nil library")
	}
	library.mu.Lock()
	defer library.mu.Unlock()
	if library.frozen {
		return fmt.Errorf("library is frozen")
	}
	if !protocol.Valid() {
		return fmt.Errorf("invalid protocol ID %q", protocol)
	}
	if factory == nil {
		return fmt.Errorf("nil factory for protocol %q", protocol)
	}
	if _, exists := library.factories[protocol]; exists || library.emulators[protocol] != nil {
		return fmt.Errorf("protocol %q is already registered", protocol)
	}
	library.factories[protocol] = factory
	return nil
}

// claim freezes the library as the party attaches it, after checking that its fixed
// entry point exists.
func (library *Library) claim(party ID) error {
	library.mu.Lock()
	defer library.mu.Unlock()
	if library.owner != "" && library.owner != party {
		return fmt.Errorf("library belongs to party %q, not party %q", library.owner, party)
	}
	if library.factories["base"] == nil {
		return fmt.Errorf("party %q requires a library entry named %q", party, "base")
	}
	library.owner = party
	library.frozen = true
	return nil
}

// has tells Schedule.Type whether either an ordinary constructor or a joint
// emulator can implement the named child.
func (library *Library) has(protocol ID) bool {
	if library == nil {
		return false
	}
	library.mu.RLock()
	defer library.mu.RUnlock()
	_, exists := library.factories[protocol]
	return exists || library.emulators[protocol] != nil
}

// newStateMachine invokes the registered constructor when the party needs a local
// actor instance.
func (library *Library) newStateMachine(protocol ID) (StateMachine, error) {
	if library == nil {
		return nil, fmt.Errorf("nil library")
	}
	library.mu.RLock()
	factory, exists := library.factories[protocol]
	library.mu.RUnlock()
	if !exists {
		return nil, fmt.Errorf("protocol %q is not registered", protocol)
	}
	machine := factory()
	if machine == nil {
		return nil, fmt.Errorf("factory for protocol %q returned nil", protocol)
	}
	machineValue := reflect.ValueOf(machine)
	if machineValue.Kind() == reflect.Pointer && machineValue.IsNil() {
		return nil, fmt.Errorf("factory for protocol %q returned nil", protocol)
	}
	return machine, nil
}
