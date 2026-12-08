// Command fifo-windowed runs the hundred-message windowed FIFO reference.
package main

import (
	"fmt"
	"io"
	"os"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/examples"
)

// run checks P2’s result after the hundred-message FIFO application becomes idle.
func run(output io.Writer) error {
	parties := examples.ConstructWindowedFIFOParties()
	transport := dissy.NewInMemoryTransport()
	scheduler := dissy.NewFIFOScheduler()
	for _, party := range parties {
		party.SetTransport(transport)
		scheduler.Attach(party)
	}
	if err := scheduler.RunUntilIdle(); err != nil {
		return err
	}
	result, ok := parties[1].GetAs[bool]("result")
	if !ok {
		return fmt.Errorf("execution became idle before P2 received all %d messages", examples.WindowedFIFOMessageCount)
	}
	if !result {
		return fmt.Errorf("P2 received incorrect messages")
	}
	_, err := fmt.Fprintf(output, "P2 received all %d messages in order.\n", examples.WindowedFIFOMessageCount)
	return err
}

func main() {
	if err := run(os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
