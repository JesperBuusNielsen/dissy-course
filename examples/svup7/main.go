// Command svup7 runs one honest seven-party vote-update phase in memory.
package main

import (
	"fmt"
	"io"
	"os"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// run drives the split-vote example and checks each party’s local update.
func run(output io.Writer) error {
	parties := examples.ConstructSVUP7Parties()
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
		if _, decided := party.GetAs[util.Bit]("decide"); decided {
			return fmt.Errorf("%s decided despite the 4–3 split in V-votes", party.Me())
		}
		update, available := party.GetAs[util.Bit]("update")
		if !available {
			return fmt.Errorf("execution became idle before %s updated", party.Me())
		}
		if _, err := fmt.Fprintf(output, "%s updated: %d\n", party.Me(), update); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintln(output, "This 4–3 split completes one SVUP phase. Updates need not agree; they are not decisions.")
	return err
}

func main() {
	if err := run(os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
