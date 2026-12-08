package dissy

// The port stores each durable body once. Its index relates a stream
// position to an endpoint-history event for drawing arrows.
type emulatorPartyInputs struct {
	ports         Inputs
	streamIndices map[ID][]int
}

// partyInputs installs the ordinary Inputs view for a passive endpoint on first use
// and reuses its cursors thereafter.
func (session *emulatorSession) partyInputs(party *Party, sid SID) *emulatorPartyInputs {
	id := party.Me()
	if inputs := session.inputs[id]; inputs != nil {
		return inputs
	}
	store := &inputStore{values: make(map[ID][]storedValue), next: make(map[ID]int)}
	inputs := &emulatorPartyInputs{ports: Inputs{store: store}, streamIndices: make(map[ID][]int)}
	// Passive endpoints have no local activation to annotate. Attach a
	// defaulting read to its source input in the current incarnation.
	store.warn = func(mid ID, read, typeName string, err error) {
		index := inputs.index(mid)
		if actor := party.actor(sid); actor != nil && index >= 0 {
			actor.mu.Lock()
			defer actor.mu.Unlock()
			if index < len(actor.history) {
				actor.warnDecoding(index, read, typeName, err, false)
			}
		}
	}
	session.inputs[id] = inputs
	return inputs
}

// append adds the newly durable body to its MID stream and remembers its original
// history index for diagram arrows.
func (inputs *emulatorPartyInputs) append(input EmulatorInput) {
	values := inputs.ports.store.values
	values[input.MID] = append(values[input.MID], storedValue{body: input.Body})
	inputs.streamIndices[input.MID] = append(inputs.streamIndices[input.MID], input.Index)
}

// index locates the next unread input in the endpoint's history without moving its
// stream cursor.
func (inputs *emulatorPartyInputs) index(mid ID) int {
	indices := inputs.streamIndices[mid]
	next := inputs.ports.store.next[mid]
	if next >= len(indices) {
		return -1
	}
	return indices[next]
}

// InputIndex identifies the local history event currently peeked by
// Inputs[party].Get(mid), or -1 if the stream has no unread value. It lets an
// emulator draw an arrow from the original input without consuming it.
func (view *EmulatorView) InputIndex(party, mid ID) int {
	view.checkOpen()
	mustValidID("input", mid)
	mustValidID("party", party)
	if inputs := view.state.inputs[party]; inputs != nil {
		return inputs.index(mid)
	}
	return -1
}
