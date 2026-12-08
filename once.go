package dissy

// Once is deterministic protocol state whose First method returns true exactly
// once. It is intentionally not concurrency-safe: one Actor activates its
// state machine sequentially.
type Once bool

// First records that the one-time action is being taken and reports whether
// this is the first call.
func (once *Once) First() bool {
	if *once {
		return false
	}
	*once = true
	return true
}
