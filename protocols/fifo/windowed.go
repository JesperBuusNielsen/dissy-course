package fifo

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
)

// WindowSize is the number of sequence positions admitted ahead of the last
// ordered output. The original FIFOR remains the one-message teaching example.
const WindowSize = 10

// WindowedFIFOR is the instructor reference for the windowed FIFO exercise.
// Like FIFOR, it takes input "peer" and outputs opaque bodies on "incoming".
// Existing FIFOS is its sender. Its zero value is ready to use.
type WindowedFIFOR struct {
	dissy.Ports
	started dissy.Once
	c       uint64 // Number of messages output in order.
}

// Activate supplies the receiving endpoint of the windowed exercise. Its parent
// observes the ordered incoming stream.
func (machine *WindowedFIFOR) Activate(schedule *dissy.Schedule) {
}
