package bank

import (
	"strings"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/payment"
	"github.com/JesperBuusNielsen/dissy-course/protocols/tob"
)

// Check catches setup errors before the bank binds its ordering and reader
// children.
func (config Config) Check() {
	if strings.TrimSpace(config.NID) == "" {
		panic(dissy.Violation{Message: "bank needs a nonempty network ID"})
	}
	seen := map[dissy.ID]bool{}
	for _, id := range config.Readers {
		if !id.Valid() || id == "order" || seen[id] {
			panic(dissy.Violation{Message: "bank readers need distinct valid IDs and may not use the order child name"})
		}
		seen[id] = true
	}
}

// validSubmission admits a locally submitted payment only after checking its
// envelope, signature and network.
func validSubmission(nid string, body dissy.Body) (tob.Transaction, bool) {
	item, ok := tob.DecodePayment(body)
	if !ok {
		return tob.Transaction{}, false
	}
	return item, verifiedPayment(nid, item) != nil
}

// verifiedPayment checks the owner's original signed bytes and returns the
// decoded instruction for this network. An invalid ordered envelope yields nil
// for settlement.
func verifiedPayment(nid string, item tob.Transaction) *payment.Transaction {
	if item.SignedPayment == nil {
		return nil
	}
	verified, err := payment.VerifyForNetwork(nid, *item.SignedPayment)
	if err != nil {
		return nil
	}
	transaction := verified.Transaction()
	return &transaction
}
