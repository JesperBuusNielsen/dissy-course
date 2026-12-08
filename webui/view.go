package webui

import "slices"

// ViewDefaults chooses the initial browser presentation. The user can change
// these settings without changing the protocol or its available deliveries.
type ViewDefaults struct {
	// ShowBase includes the application actor at the root of each party.
	ShowBase bool `json:"showBase"`
	Verbose  bool `json:"verbose"`
	// AutoStep lets the explorer run available local actor steps while the
	// student chooses message deliveries.
	AutoStep bool `json:"autoStep"`
	// GlobalTime uses the explorer's observation order to lay out timelines
	// across parties.
	GlobalTime bool `json:"globalTime"`
	// FoldEmulators places emulated child timelines on their parent's line
	// while preserving the identities of the ports.
	FoldEmulators bool `json:"foldEmulators"`
	// ColouredMIDs selects message IDs to highlight in the initial diagram.
	ColouredMIDs []string `json:"colouredMIDs"`
}

// SetViewDefaults configures an explorer before it is served. Nil keeps the
// ordinary browser defaults; refresh and reset retain the user's later choices.
func (server *Server) SetViewDefaults(view *ViewDefaults) {
	server.mu.Lock()
	defer server.mu.Unlock()
	server.viewDefaults = cloneViewDefaults(view)
}

// cloneViewDefaults detaches the coloured MID list so each viewer configuration
// can be used without sharing mutable settings.
func cloneViewDefaults(view *ViewDefaults) *ViewDefaults {
	if view == nil {
		return nil
	}
	copy := *view
	copy.ColouredMIDs = slices.Clone(view.ColouredMIDs)
	return &copy
}
