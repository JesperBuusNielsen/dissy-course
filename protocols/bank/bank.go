// Package bank replicates a teaching bank over the Library's TOB service.
package bank

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/tob"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// NetworkID distinguishes the replicated example from the CSAUDUMB edge.
const NetworkID = "CSAUMAIN"

// Config names the ledger network and the registered readers for this bank
// replica. The library binding for TOB supplies the ordering protocol.
type Config struct {
	// Network identity compared with wallet signatures before settlement.
	NID string `json:"nid"`
	// Registered reader identities for which this bank opens local ReaderServer children.
	Readers []dissy.ID `json:"readers,omitempty"`
}

// Bank accepts signed payments on ingress and repeated reads on GetHeight,
// GetBalance, and GetTransactions. Each ordered record triggers settlement of
// globally oldest funded payments. Private submissions do not change balances.
// Config is fixed by the parent before the first activation.
// state holds the shared settlement engine. reads and transactionReads retain
// requests from the parent for a prefix this replica has yet to reach.
// readerState tracks requests from the registered reader children separately.
// DISSYF SNIPPET BankStruct BEGIN
type Bank struct {
	dissy.Ports
	started          dissy.Once
	state            State
	reads            []BalanceRequest
	transactionReads []TransactionsRequest
	readerState
}

// DISSYF SNIPPET BankStruct END

// Activate verifies ingress, consumes the ordered stream, and answers local or
// registered-reader requests from the resulting ledger prefix.
// DISSYF SNIPPET BankActivate BEGIN
func (machine *Bank) Activate(schedule *dissy.Schedule) {
	config, ok := machine.Inputs.GetAs[Config]("config")
	if !ok {
		return
	}
	if machine.started.First() {
		config.Check()
		schedule.Type("order", "TOB")
		schedule.Input("order", "start", true)
		machine.startReaders(schedule, config)
	}

	// Check client submissions before passing them to total-order broadcast.
	for body := range util.Inputs[dissy.Body](machine.Inputs, "ingress") {
		if item, ok := validSubmission(config.NID, body); ok {
			schedule.Input("order", "ingress", item)
		}
	}
	for item := range util.Outputs[tob.Transaction](machine.Outputs, "order", "egress") {
		// A Byzantine proposal does not make a payment authentic.
		transaction := verifiedPayment(config.NID, item)
		machine.state.ApplyOrdered(transaction, item.TimeUTC)
	}
	// Reads remain available even when the next ordering phase is blocked.
	machine.answerReads(schedule)
	machine.serveReaders(schedule, config)
}

// DISSYF SNIPPET BankActivate END
