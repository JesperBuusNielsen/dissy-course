package dissy

import "strings"

// Retirement is a parent effect. The index is only a scheduling/durability
// cache; the parent's history remains its recoverable source of truth.
type retirement struct {
	source    Endpoint
	durableAt int
	released  bool
}

// sidWithin identifies a subtree by complete session components, including its
// root.
func sidWithin(sid, root SID) bool {
	return sid == root || strings.HasPrefix(string(sid), string(root)+"/")
}

// Retired reports whether this local session is inside a retired subtree,
// including a typed child which never needed to construct a StateMachine.
func (party *Party) Retired(sid SID) bool {
	party.domain.actions.RLock()
	defer party.domain.actions.RUnlock()
	return party.isRetired(sid)
}

// isRetired looks up the retirement of a local session, including a child whose
// machine was never constructed.
func (party *Party) isRetired(sid SID) bool {
	party.mu.RLock()
	defer party.mu.RUnlock()
	return party.isRetiredLocked(sid)
}

// isRetiredLocked checks all recorded retirement roots while the caller protects
// the Party tree.
func (party *Party) isRetiredLocked(sid SID) bool {
	for root := range party.retirements {
		if sidWithin(sid, root) {
			return true
		}
	}
	return false
}

// Do not lock descendants here: a grandchild may be in Activate and must be
// allowed to finish. The atomic gate prevents subsequent steps without touching
// that activation's private state. Newly constructed descendants inherit it.
func (party *Party) retireSubtree(source, target Endpoint, durableAt int) {
	party.mu.Lock()
	if _, exists := party.retirements[target.SID]; !exists {
		party.retirements[target.SID] = retirement{source: source, durableAt: durableAt}
	}
	var stopped []Endpoint
	for sid, actor := range party.actors {
		if sidWithin(sid, target.SID) {
			actor.retired.Store(true)
			stopped = append(stopped, actor.endpoint)
		}
	}
	for sid := range party.incoming {
		if sidWithin(sid, target.SID) {
			delete(party.incoming, sid)
		}
	}
	party.mu.Unlock()
	// Withdrawing listens does not release outgoing Sends or duplicate ACKs.
	// Their release waits for persistence of the parent's retirement record.
	for _, endpoint := range stopped {
		party.transport.transportRuntime().cancelActor(endpoint)
	}
}

// Called before publishing the new durability horizon to Transport, or after
// a complete action when no Persist is attached. No disk I/O occurs here.
func (party *Party) releaseRetirements(frontiers map[Endpoint]int) {
	party.mu.Lock()
	var roots []Endpoint
	for sid, retired := range party.retirements {
		if retired.released || frontiers[retired.source] < retired.durableAt {
			continue
		}
		retired.released = true
		party.retirements[sid] = retired
		roots = append(roots, Endpoint{SID: sid, Party: party.Me()})
	}
	party.mu.Unlock()
	for _, endpoint := range roots {
		party.transport.transportRuntime().retireSubtree(endpoint)
	}
}

// Recovery replaces volatile retirements with exactly the durable parent
// records. Transport restores the same roots before importing obligations.
func (party *Party) restoreRetirements(roots []SID) {
	party.mu.Lock()
	defer party.mu.Unlock()
	party.retirements = make(map[SID]retirement, len(roots))
	for _, root := range roots {
		party.retirements[root] = retirement{released: true}
	}
	for sid, actor := range party.actors {
		actor.retired.Store(party.isRetiredLocked(sid))
	}
}
