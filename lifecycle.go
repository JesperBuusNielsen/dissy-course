package dissy

import (
	"fmt"
	"sync"
)

// failureDomain coordinates one Party's shutdown and consistent durable cuts.
// Some storage tests exercise cuts across multiple Parties in a shared domain.
// Ordinary actions share the barrier; recovery and terminal failure
// take it exclusively. Actor-family exclusion remains local to each Party.
type failureDomain struct {
	// Ordinary actions share this gate. Recovery and final failure take it
	// exclusively.
	actions sync.RWMutex
	mu      sync.RWMutex
	parties []*Party
	// The first fatal cause immediately closes admission. Already admitted
	// actions can finish before the final failure is published.
	stopping error
	// The cause retained for the driver after the exclusive shutdown step
	// completes.
	failure error
	// Blocks new ingress and ordinary activations while local replay
	// reconstructs the durable prefix.
	recovering   bool
	checkpointMu sync.Mutex
	// Concurrent snapshot requests share this pending completion until effects
	// are released or recovery cancels it.
	checkpoint *partyCheckpoint
}

// attach records a party whose actions and checkpoints share this barrier.
func (domain *failureDomain) attach(party *Party) {
	domain.mu.Lock()
	domain.parties = append(domain.parties, party)
	domain.mu.Unlock()
}

// operational checks whether new ordinary actions may enter during execution,
// recovery or shutdown.
func (domain *failureDomain) operational() error {
	domain.mu.RLock()
	defer domain.mu.RUnlock()
	if domain.failure != nil {
		return fmt.Errorf("runtime has failed: %w", domain.failure)
	}
	if domain.stopping != nil {
		return fmt.Errorf("runtime is stopping after a fatal action: %w", domain.stopping)
	}
	if domain.recovering {
		return fmt.Errorf("party is replaying its durable history: %w", ErrActionUnavailable)
	}
	return nil
}

// Failure returns the first fatal cause, including one still waiting for admitted
// actions to finish.
func (domain *failureDomain) Failure() error {
	domain.mu.RLock()
	defer domain.mu.RUnlock()
	if domain.failure != nil {
		return domain.failure
	}
	return domain.stopping
}

// requestFailure closes the gate before the failing action releases its lock.
func (domain *failureDomain) requestFailure(err error) {
	if err == nil {
		return
	}
	domain.mu.Lock()
	if domain.failure == nil && domain.stopping == nil {
		domain.stopping = err
	}
	domain.mu.Unlock()
}

// finishFailure takes the exclusive barrier to complete shutdown after previously
// admitted actions finish.
func (domain *failureDomain) finishFailure() {
	domain.actions.Lock()
	domain.finishFailureLocked()
	domain.actions.Unlock()
}

// finishFailureLocked publishes the failure, wakes the participating drivers and
// arranges for network workers to stop.
func (domain *failureDomain) finishFailureLocked() {
	domain.mu.Lock()
	if domain.failure != nil || domain.stopping == nil {
		domain.mu.Unlock()
		return
	}
	domain.failure, domain.stopping = domain.stopping, nil
	parties := append([]*Party(nil), domain.parties...)
	domain.mu.Unlock()
	for _, party := range parties {
		party.notify()
	}
	// A transport failure callback may run in its own receiver loop. Closing and
	// joining that loop synchronously here would wait for itself.
	var networkParties []*Party
	for _, party := range parties {
		// INMEM has no network workers to stop and can be shared by otherwise
		// independent Parties. Teaching drivers stop the whole exercise.
		if party.transport != nil && party.transport.transportRuntime().mode != TransportInMemory {
			networkParties = append(networkParties, party)
		}
	}
	go closePartyTransports(networkParties)
}

// closePartyTransports closes a shared transport once even when multiple
// participants are shutting down.
func closePartyTransports(parties []*Party) {
	closed := make(map[*transportRuntime]struct{})
	for _, party := range parties {
		if party.transport != nil {
			runtime := party.transport.transportRuntime()
			if _, already := closed[runtime]; already {
				continue
			}
			closed[runtime] = struct{}{}
			_ = party.transport.Close()
		}
	}
}
