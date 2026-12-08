// Command fifo-interactive runs four short messages through FIFO, with the
// browser selecting Scheduler actions. The book's structured-transaction base is separate.
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/webui"
)

// DISSYF NAMEDPATH FIFOWEB

func main() {
	address := flag.String("addr", "127.0.0.1:8080", "HTTP listen address")
	flag.Parse()

	server, err := webui.NewRecovery(func() ([]*dissy.Party, *dissy.Scheduler, error) {
		parties := examples.ConstructFIFOMessageParties()

		transport := dissy.NewInMemoryTransport()
		scheduler := dissy.NewScheduler()
		for _, party := range parties {
			party.SetTransport(transport)
			scheduler.Attach(party)
		}
		return parties, scheduler, nil
	})
	if err != nil {
		log.Fatal(err)
	}
	defer server.Close()
	fmt.Printf("FIFO Execution Explorer: http://%s\n", *address)
	if err := http.ListenAndServe(*address, server.Handler()); err != nil {
		// Fatal exits without running defers; release temporary logs first.
		if closeErr := server.Close(); closeErr != nil {
			log.Print(closeErr)
		}
		log.Fatal(err)
	}
}
