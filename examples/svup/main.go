// Command svup runs one honest four-party vote-update phase.
package main

import (
	"fmt"
	"io"
	"os"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// run drives one four-party phase and reports its observed outputs.
func run(output io.Writer) error {
	parties := examples.ConstructSVUPParties()
	scheduler := dissy.NewFIFOScheduler()
	transport := dissy.NewInMemoryTransport()
	for _, party := range parties {
		party.SetTransport(transport)
		scheduler.Attach(party)
	}
	if err := scheduler.RunUntilIdle(); err != nil {
		return err
	}
	for _, party := range parties {
		update, updated := party.GetAs[util.Bit]("update")
		decide, decided := party.GetAs[util.Bit]("decide")
		if !updated && !decided {
			return fmt.Errorf("execution became idle before %s updated or decided", party.Me())
		}
		if updated {
			if _, err := fmt.Fprintf(output, "%s updated: %d\n", party.Me(), update); err != nil {
				return err
			}
		}
		if decided {
			if _, err := fmt.Fprintf(output, "%s decided: %d\n", party.Me(), decide); err != nil {
				return err
			}
		}
	}
	_, err := fmt.Fprintln(output, "This 2–2 split updates without deciding; ABA starts the next phase.")
	return err
}

func main() {
	if err := run(os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
