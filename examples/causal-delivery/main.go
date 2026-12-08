// Command causal-delivery runs causal broadcast over buffered unordered streams.
// DISSYF NAMEDPATH CAUSALDEMO
package main

import (
	"fmt"
	"io"
	"os"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/protocols/broadcast"
)

// run checks and prints the arrivals from the causal service at each party.
func run(output io.Writer) error {
	parties := examples.ConstructCausalDeliveryParties()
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
		for _, want := range []broadcast.Arrival[string]{{Sender: "P1", Body: "question"}, {Sender: "P2", Body: "reply"}} {
			got, ok := party.NextAs[broadcast.Arrival[string]]("arrivals")
			if !ok || got != want {
				return fmt.Errorf("%s arrival = %v, %v; want %v", party.Me(), got, ok, want)
			}
			if _, err := fmt.Fprintf(output, "%s received %s from %s\n", party.Me(), got.Body, got.Sender); err != nil {
				return err
			}
		}
		if _, ok := party.Next("arrivals"); ok {
			return fmt.Errorf("%s produced an extra arrival", party.Me())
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
