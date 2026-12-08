// Command bracha7 runs an honest seven-party reliable broadcast.
package main

import (
	"fmt"
	"io"
	"os"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/examples"
)

// run drives the seven-party broadcast and checks the receiving applications’
// results.
func run(output io.Writer) error {
	parties := examples.ConstructBracha7Parties()
	transport := dissy.NewInMemoryTransport()
	scheduler := dissy.NewFIFOScheduler()
	for _, party := range parties {
		party.SetTransport(transport)
		scheduler.Attach(party)
	}
	if err := scheduler.RunUntilIdle(); err != nil {
		return err
	}
	for _, party := range parties {
		result, available := party.GetAs[bool]("result")
		if !available {
			return fmt.Errorf("execution became idle before %s received the broadcast", party.Me())
		}
		if !result {
			return fmt.Errorf("%s received a value different from the sender's input", party.Me())
		}
	}
	_, err := fmt.Fprintln(output, "All 7 parties received the same broadcast: hello.")
	return err
}

func main() {
	if err := run(os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
