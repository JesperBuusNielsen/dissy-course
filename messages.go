package dissy

import (
	"cmp"
	"iter"
	"slices"
)

// add indexes an admitted message immediately and queues its key for the unread
// iterator's next activation boundary.
func (store *messageStore) add(key localMessageKey, message storedMessage) {
	store.values[key] = message
	store.pending = append(store.pending, key)
}

// Publish only at the activation boundary, shared by live execution and replay.
// Never sort the published prefix: an unread cursor must keep its place.
func (store *messageStore) beginActivation() {
	slices.SortFunc(store.pending, func(left, right localMessageKey) int {
		return cmp.Or(cmp.Compare(left.from, right.from), cmp.Compare(left.mid, right.mid))
	})
	store.ordered = append(store.ordered, store.pending...)
	store.pending = store.pending[:0]
}

// All yields sender and MID for every message published to Activate, without
// consuming anything. Each activation appends its newly admitted messages in
// lexicographic (sender, MID) order, retaining earlier batches in place. Thus
// iteration never reveals Receive order within an activation's ingress batch.
// Use Get or GetAs to read a body. Messages admitted since the last activation
// join the iteration at the next activation, including self-sends from egress.
func (messages Messages) All() iter.Seq2[ID, ID] {
	return func(yield func(ID, ID) bool) {
		if messages.store == nil {
			return
		}
		for _, key := range messages.store.ordered {
			if !yield(key.from, key.mid) {
				return
			}
		}
	}
}

// Unread yields sender and MID in the same order as All, advancing the shared
// cursor before each yield. Breaking leaves unvisited messages for a later
// iteration, including later activations. Copies of Messages share the cursor;
// All, Get, and GetAs do not advance it. Iteration never removes stored bodies.
// An unread tail does not itself make an Actor stepable.
func (messages Messages) Unread() iter.Seq2[ID, ID] {
	return func(yield func(ID, ID) bool) {
		if messages.store == nil {
			return
		}
		store := messages.store
		end := len(store.ordered)
		for store.next < end {
			key := store.ordered[store.next]
			store.next++
			if !yield(key.from, key.mid) {
				return
			}
		}
	}
}
