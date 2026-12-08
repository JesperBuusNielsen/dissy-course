// Command bracha runs one honest four-party reliable broadcast using the same
// example construction as the browser.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/examples"
)

// run drives the honest broadcast and reports the local outcome at each party.
func run(output io.Writer) error {
	parties := examples.ConstructBrachaParties()

	transport := dissy.NewInMemoryTransport()
	scheduler := dissy.NewFIFOScheduler()
	for _, party := range parties {
		party.SetTransport(transport)
		scheduler.Attach(party)
	}
	for actions := 0; actions < 1000; actions++ {
		acted, err := scheduler.Advance()
		if err != nil {
			return err
		}
		if acted {
			continue
		}
		for _, party := range parties {
			if !party.Terminated("/base") {
				return fmt.Errorf("execution became idle before %s delivered", party.Me())
			}
			for _, event := range party.History("/base") {
				if event.Kind == dissy.EventOutput && event.MID == "msg" {
					var value string
					if err := json.Unmarshal(event.Body, &value); err != nil {
						return err
					}
					fmt.Fprintf(output, "%s delivered: %s\n", party.Me(), value)
				}
			}
		}
		return nil
	}
	return fmt.Errorf("execution exceeded 1000 scheduler actions")
}

func main() {
	if err := run(os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
