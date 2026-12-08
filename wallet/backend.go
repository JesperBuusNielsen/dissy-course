package wallet

import (
	"context"
	"fmt"

	"github.com/JesperBuusNielsen/dissy-course/payment"
)

// NetworkInfo tells the wallet which network and reader to name in its signed
// account reads.
type NetworkInfo struct {
	// NID identifies the ledger on which a payment or account read is
	// authorized.
	NID string `json:"nid"`
	// ReaderID identifies the edge to which the wallet grants a particular
	// account read.
	ReaderID string `json:"readerID"`
}

// Submission acknowledges forwarding work, never ledger inclusion or execution.
// Payment signatures authorize spending, not reading either party's balance.
type Submission struct {
	// Transaction echoes the forwarded signed instruction's decoded fields.
	Transaction payment.Transaction `json:"transaction"`
	// Status is queued when the backend accepted the submission. Account
	// history provides the payment's subsequent ledger status.
	Status string `json:"status"`
}

// Backend is identical for the disposable bank and a DISSY quorum reader.
// Canceling an HTTP wait does not revoke an admitted protocol operation.
type Backend interface {
	// Network supplies the identifiers the browser uses when signing a read.
	Network() NetworkInfo
	// Head discovers a public ledger height for a network and request ID.
	Head(context.Context, string, string) (payment.Head, error)
	// Balance reads an owner-authorized balance at the signed height.
	Balance(context.Context, payment.SignedRead) (payment.BalanceView, error)
	// Transactions reads an owner-authorized history at the signed height.
	Transactions(context.Context, payment.SignedRead) (payment.TransactionsView, error)
	// Submit forwards the original signed payment. The wallet checks its account
	// history to learn whether the payment executed.
	Submit(context.Context, payment.SignedPayment) (Submission, error)
}

// Dummy uses the same bank engine, signed read policy, and public interface.
// Its in-memory ledger remains explicitly trusted and disposable.
type Dummy struct{ ledger *payment.Ledger }

// NewDummy creates a fresh practice edge with an empty in-memory payment
// ledger.
func NewDummy() *Dummy { return &Dummy{ledger: payment.NewLedger()} }

// Network returns the fixed identifiers used in dummy-wallet requests.
func (*Dummy) Network() NetworkInfo { return NetworkInfo{payment.NetworkID, "dummy"} }

// Head reports the latest ordered height directly from the trusted dummy
// ledger.
func (dummy *Dummy) Head(_ context.Context, nid, _ string) (payment.Head, error) {
	return dummy.ledger.Head(nid)
}

// Balance authenticates the owner's permission for this reader, account,
// operation and height before reading the balance.
func (dummy *Dummy) Balance(_ context.Context, signed payment.SignedRead) (payment.BalanceView, error) {
	claim, err := payment.VerifyReadForNetwork(payment.NetworkID, dummy.Network().ReaderID, signed)
	if err != nil {
		return payment.BalanceView{}, err
	}
	if claim.Operation != payment.ReadBalance {
		return payment.BalanceView{}, fmt.Errorf("signature does not authorize a balance read")
	}
	return dummy.ledger.BalanceAtHeight(claim.NID, claim.Account, claim.Height)
}

// Transactions authenticates a history read and returns activity from the same
// shared settlement engine as the real bank.
func (dummy *Dummy) Transactions(_ context.Context, signed payment.SignedRead) (payment.TransactionsView, error) {
	claim, err := payment.VerifyReadForNetwork(payment.NetworkID, dummy.Network().ReaderID, signed)
	if err != nil {
		return payment.TransactionsView{}, err
	}
	if claim.Operation != payment.ReadTransactions {
		return payment.TransactionsView{}, fmt.Errorf("signature does not authorize a transaction read")
	}
	return dummy.ledger.TransactionsAtHeight(claim.NID, claim.Account, claim.Height)
}

// Submit gives the signed instruction to the dummy ledger and exposes the same
// forwarding acknowledgement as a real reader.
func (dummy *Dummy) Submit(_ context.Context, signed payment.SignedPayment) (Submission, error) {
	receipt, err := dummy.ledger.Submit(signed)
	return Submission{Transaction: receipt.Transaction, Status: "queued"}, err
}
