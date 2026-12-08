package buffered

import dissy "github.com/JesperBuusNielsen/dissy-course"

// DefaultWindow is the number of receive listens an endpoint opens when its
// parent leaves Window at zero.
const DefaultWindow = 10

// Config is setup, separate from the application body streams. Both endpoints
// use the same SID and name each other as Peer. A zero Window means ten listens.
type Config struct {
	// Party at the other endpoint of this channel session. A self-channel names
	// the local party.
	Peer dissy.ID `json:"peer"`
	// Maximum number of outstanding numbered listens at this endpoint. Zero
	// requests DefaultWindow.
	Window int `json:"window,omitempty"`
}

// WindowSize returns the effective receive window for this endpoint.
func (config Config) WindowSize() int {
	if config.Window == 0 {
		return DefaultWindow
	}
	return config.Window
}

// Check validates the peer ID and receive window before the channel opens its
// first listen.
func (config Config) Check() {
	if !config.Peer.Valid() {
		panic(dissy.Violation{Message: "BufferedChannel requires a valid peer"})
	}
	if config.WindowSize() < 1 {
		panic(dissy.Violation{Message: "BufferedChannel requires a positive listen window"})
	}
}
