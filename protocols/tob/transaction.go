// Package tob orders a stream of signed payment envelopes using broadcast and
// agreement children.
// The bank binds one of the four- or seven-replica implementations under the name TOB.
package tob

import (
	"encoding/json"
	"strings"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/payment"
)

// Transaction carries the original signed payload and TOB's agreed ledger time.
// TimeUTC is ordering metadata, never part of the client's signed instruction.
// DISSYF SNIPPET TOBTransaction BEGIN
type Transaction struct {
	*payment.SignedPayment
	TimeUTC time.Time `json:"timeUTC,omitzero"`
}

// DISSYF SNIPPET TOBTransaction END

// Proposal is one sender's frozen list and recorded proposal-clock reading.
// Bracha carries this object opaquely, without unpacking signed payloads.
type Proposal struct {
	// Ordered within this sender’s batch. Other senders’ batches are joined in agreed order.
	Transactions []Transaction `json:"transactions"`
	// The proposing replica’s recorded UTC choice, clamped to its preceding ledger time.
	Stamp time.Time `json:"stamp"`
}

// Payment wraps the original signed envelope for ordering. The ordering
// protocol supplies TimeUTC when it emits the transaction.
func Payment(value payment.SignedPayment) Transaction {
	return Transaction{SignedPayment: &value}
}

// DecodePayment admits signed-envelope-shaped records without verifying them.
// Only TOB supplies ledger time. Bank verifies the original payload separately.
func DecodePayment(body dissy.Body) (Transaction, bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil || fields == nil {
		return Transaction{}, false
	}
	for name := range fields {
		if strings.EqualFold(name, "timeUTC") || strings.EqualFold(name, "endPhase") {
			return Transaction{}, false
		}
	}
	var signed payment.SignedPayment
	if json.Unmarshal(body, &signed) != nil || len(signed.Payload) == 0 {
		return Transaction{}, false
	}
	return Payment(signed), true
}

// A malformed batch means an empty list stamped with the preceding ledger time.
// Malformed individual records are discarded without reordering the others.
func decodeProposal(body dissy.Body, lastTime time.Time) Proposal {
	var wire struct {
		Transactions []dissy.Body `json:"transactions"`
		Stamp        time.Time    `json:"stamp"`
	}
	if json.Unmarshal(body, &wire) != nil || wire.Transactions == nil || wire.Stamp.IsZero() {
		return Proposal{Transactions: []Transaction{}, Stamp: lastTime}
	}
	proposal := Proposal{Transactions: []Transaction{}, Stamp: wire.Stamp.UTC()}
	for _, record := range wire.Transactions {
		if transaction, ok := DecodePayment(record); ok {
			proposal.Transactions = append(proposal.Transactions, transaction)
		}
	}
	return proposal
}
