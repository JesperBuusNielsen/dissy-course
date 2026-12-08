package dissy

// DecodingWarning is a local debugging annotation, not a protocol Event.
// HistoryIndex identifies the reading activation, or the producing Output for
// an external Party read, or the source Input read by a joint emulator.
// Neither Go type names nor diagnostics enter journals.
// Replaying an ordinary actor regenerates its reads. Party and emulator
// callbacks are not replayed as actor activations.
type DecodingWarning struct {
	HistoryIndex int `json:"historyIndex"`
	// The port operation that attempted to interpret the body.
	Read string `json:"read"`
	// The Go type requested by the reader. Message contains the local decoder's
	// explanation.
	Type    string `json:"type"`
	Message string `json:"message"`
	// Set for a caller reading a base output through Party. Replaying the actor
	// cannot reproduce the caller's read.
	External bool `json:"external,omitempty"`
}

// decodeWarningSink attaches a defaulting typed read to the owning actor's local
// diagnostics while the caller still has the read position.
type decodeWarningSink func(mid ID, read, typeName string, err error)

// The caller owns the Actor lock, as it does for the read itself. Duplicate
// reads of one value in an activation need only one debugging annotation.
func (actor *actorRuntime) warnDecoding(index int, read, typeName string, err error, external bool) {
	warning := DecodingWarning{
		HistoryIndex: index, Read: read, Type: typeName,
		Message: err.Error(), External: external,
	}
	for _, existing := range actor.decodingWarnings {
		if existing == warning {
			return
		}
	}
	actor.decodingWarnings = append(actor.decodingWarnings, warning)
}

// DecodingWarnings returns detached diagnostics for the current incarnation of
// an Actor. Reading them cannot advance execution, persistence, or replay.
func (party *Party) DecodingWarnings(sid SID) []DecodingWarning {
	party.domain.actions.RLock()
	defer party.domain.actions.RUnlock()
	actor := party.actor(sid)
	if actor == nil {
		return nil
	}
	actor.mu.Lock()
	defer actor.mu.Unlock()
	return append([]DecodingWarning(nil), actor.decodingWarnings...)
}
