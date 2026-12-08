// Command bank runs four replicas with either total-order broadcast:
// -tob four waits for four Bracha proposals; -tob three selects using ABA.
// DISSYF NAMEDPATH BANKDEMO
package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bank"
)

// run executes the bank demonstration with the default ordering service.
func run(output io.Writer) error {
	return runWithTOB(output, "four")
}

// runWithTOB selects the named ordering implementation and checks the same
// historical account reads at all four parties.
func runWithTOB(output io.Writer, protocol string) error {
	construct := examples.ConstructBankParties
	switch protocol {
	case "four":
	case "three":
		construct = examples.ConstructThreeBrachaBankParties
	default:
		return fmt.Errorf("unknown TOB %q: choose four or three", protocol)
	}
	parties, err := construct()
	if err != nil {
		return err
	}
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
		for _, want := range []struct {
			height  uint64
			balance string
		}{{0, "100"}, {1, "100"}, {2, "50"}, {3, "50"}, {4, "50"}} {
			reply, ok := party.NextAs[bank.BalanceReply]("balances")
			if !ok || reply.Height != want.height || reply.Balance == nil || reply.Balance.String() != want.balance {
				return fmt.Errorf("%s: incorrect balance at height %d: %+v", party.Me(), want.height, reply)
			}
		}
		height, ok := party.NextAs[bank.HeightReply]("heights")
		if !ok || height.Height != 4 {
			return fmt.Errorf("%s: missing final height four", party.Me())
		}
		if _, err := fmt.Fprintf(output, "%s: A has 50 at height 4; historical reads agree.\n", party.Me()); err != nil {
			return err
		}
	}
	return nil
}

func main() {
	protocol := flag.String("tob", "four", "total-order broadcast: four or three")
	flag.Parse()
	if err := runWithTOB(os.Stdout, *protocol); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
