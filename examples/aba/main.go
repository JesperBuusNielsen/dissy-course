// Command aba runs honest four-party asynchronous binary agreement.
package main

import (
	"fmt"
	"io"
	"os"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// run drives four agreement endpoints to an idle execution and checks their
// decisions.
func run(output io.Writer) error {
	parties := examples.ConstructABAParties()
	scheduler := dissy.NewFIFOScheduler()
	transport := dissy.NewInMemoryTransport()
	for _, party := range parties {
		party.SetTransport(transport)
		scheduler.Attach(party)
	}
	if err := scheduler.RunUntilIdle(); err != nil {
		return err
	}
	var decision util.Bit
	for i, party := range parties {
		b, ok := party.GetAs[util.Bit]("decide")
		if !ok {
			return fmt.Errorf("execution became idle before %s decided", party.Me())
		}
		if i == 0 {
			decision = b
		} else if b != decision {
			return fmt.Errorf("%s decided %d, while P1 decided %d", party.Me(), b, decision)
		}
		if _, err := fmt.Fprintf(output, "%s decided: %d\n", party.Me(), b); err != nil {
			return err
		}
	}
	return nil
}

func main() {
	if err := run(os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
