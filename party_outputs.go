package dissy

// rootOutput pairs the base actor's output with the history length required for
// external visibility.
type rootOutput struct {
	body      Body
	durableAt int // end of the producing activation's records; cuts contain complete actions
}

// rootOutputStore groups the base actor's results by MID for Party reads.
// The external cursor is volatile. Next advances it only after the output
// becomes visible, which requires a published checkpoint when Persist is attached.
type rootOutputStore struct {
	values map[ID][]rootOutput
	next   map[ID]int
}

// Get peeks at the next unread output from the Party's single root application,
// returning a clone without advancing the default cursor for that MID.
// With Persist attached, outputs become visible only after a successful Snapshot.
// Without Persist, completed actions are immediately visible.
func (party *Party) Get(mid ID) (Body, bool) {
	mustValidID("output", mid)
	return party.readRootOutputs(func(root *actorRuntime) (Body, bool) {
		return party.rootOutputAt(root, mid, root.rootOutputs.next[mid])
	})
}

// GetAs decodes the next unread root output as T without advancing the cursor.
func (party *Party) GetAs[T any](mid ID) (T, bool) {
	body, ok := party.Get(mid)
	if !ok {
		var zero T
		return zero, false
	}
	return decodeBody[T](body), true
}

// Next reads and advances the default cursor for one root-output MID. Next and
// NextAs share that cursor; Get peeks at it without advancing. An output awaiting
// persistence is unavailable and does not advance the cursor.
func (party *Party) Next(mid ID) (Body, bool) {
	mustValidID("output", mid)
	return party.readRootOutputs(func(root *actorRuntime) (Body, bool) {
		index := root.rootOutputs.next[mid]
		body, ok := party.rootOutputAt(root, mid, index)
		if ok {
			root.rootOutputs.next[mid] = index + 1
		}
		return body, ok
	})
}

// NextAs consumes the next visible base output for this MID and decodes it as T. It
// shares the default cursor with Next and Get.
func (party *Party) NextAs[T any](mid ID) (T, bool) {
	body, ok := party.Next(mid)
	if !ok {
		var zero T
		return zero, false
	}
	return decodeBody[T](body), true
}

// Stream creates an independent cursor, starting at the first output. It can
// be created before the application produces any outputs and sees later ones
// under the same persistence rule as Get and Next.
// External read cursors are volatile and are not part of Actor replay.
func (party *Party) Stream(mid ID) *Stream[Body] {
	return party.StreamAs[Body](mid)
}

// StreamAs creates an independent typed cursor from the first visible output on
// this MID. Its later calls can see newly persisted output.
func (party *Party) StreamAs[T any](mid ID) *Stream[T] {
	mustValidID("output", mid)
	return &Stream[T]{read: func(index int) (Body, bool) {
		return party.readRootOutputs(func(root *actorRuntime) (Body, bool) {
			return party.rootOutputAt(root, mid, index)
		})
	}}
}

// rootOutputAt checks the producing step's durable frontier before giving an
// external reader its own copy of an output.
func (party *Party) rootOutputAt(root *actorRuntime, mid ID, index int) (Body, bool) {
	values := root.rootOutputs.values[mid]
	if index >= len(values) {
		return nil, false
	}
	value := values[index]
	if party.persist != nil && !party.persist.durable(root.endpoint, value.durableAt) {
		return nil, false
	}
	return cloneBody(value.body), true
}

// readRootOutputs holds the root's lock and the recovery barrier while a reader
// inspects outputs and updates its cursor.
func (party *Party) readRootOutputs(read func(*actorRuntime) (Body, bool)) (Body, bool) {
	if party == nil {
		return nil, false
	}
	party.domain.actions.RLock()
	defer party.domain.actions.RUnlock()
	root := party.actor(BaseSID)
	if root == nil {
		return nil, false
	}
	root.mu.Lock()
	defer root.mu.Unlock()
	// Check after acquiring the Actor lock: an in-flight Step may have failed
	// while this reader waited. Never publish an incomplete failed egress.
	if party.domain.operational() != nil {
		return nil, false
	}
	return read(root)
}
