// Command fifo runs the four-transaction FIFO example with an automatic FIFO
// scheduler. fifo-interactive uses a separate four-message base for the browser.
package main

import (
	"fmt"
	"io"
	"os"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/examples"
)

// DISSYF SNIPPET FIFOPARTIES BEGIN
func run(output io.Writer) error {
	parties := examples.ConstructFIFOParties()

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
		return fmt.Errorf("execution became idle before P2 produced its result")
	}
	if !result {
		return fmt.Errorf("P2 received incorrect transactions")
	}
	fmt.Fprintln(output, "P2 received all 4 transactions in order.")
	return nil
}

// DISSYF SNIPPET FIFOPARTIES END

func main() {
	if err := run(os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
