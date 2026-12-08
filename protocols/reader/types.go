// Package reader implements the registered edge's quorum logic in DISSY.
package reader

import (
	"fmt"
	"strings"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/payment"
)

// ReplicaCount selects one of the two bank protocols supplied by the course.
// The default is four replicas.
type ReplicaCount int

// Valid reports whether the course provides a reader for this replica count,
// including the default.
func (n ReplicaCount) Valid() bool { return n == 0 || n == 4 || n == 7 }

// Servers returns the party IDs the reader contacts, in a deterministic order.
func (n ReplicaCount) Servers() []dissy.ID {
	switch n {
	case 0, 4:
		return []dissy.ID{"P1", "P2", "P3", "P4"}
	case 7:
		return []dissy.ID{"P1", "P2", "P3", "P4", "P5", "P6", "P7"}
	default:
		panic(dissy.Violation{Message: "bank supports four or seven replicas"})
	}
}

// faults returns the Byzantine fault bound used to calculate the reader's
// quorums.
func (n ReplicaCount) faults() int {
	if n == 7 {
		return 2
	}
	return 1
}

// Config tells the reader-side actor which network, reader identity and replica
// set its requests belong to.
type Config struct {
	// Network that payments and wallet read claims must name.
	NID string `json:"nid"`
	// Registered DISSY party identity of this reader.
	ReaderID dissy.ID `json:"readerID"`
	// Membership used to contact the replicas and count distinct replies.
	Replicas ReplicaCount `json:"replicas,omitempty"`
}

// ServerConfig tells a bank-side endpoint which reader may use its channel
// and which network that reader's signed requests must name.
type ServerConfig struct {
	// Network named in wallet read claims and signed payments.
	NID string `json:"nid"`
	// Registered peer this bank endpoint talks to over its channel.
	ReaderID dissy.ID `json:"readerID"`
}

// checkReaderIdentity checks the common setup required at both ends of a
// registered reader channel.
func checkReaderIdentity(nid string, readerID dissy.ID) {
	if strings.TrimSpace(nid) == "" || !readerID.Valid() {
		panic(dissy.Violation{Message: "reader needs a network and registered party ID"})
	}
}

// Check verifies the reader has its own identity, distinct from every bank
// replica.
func (config Config) Check() {
	checkReaderIdentity(config.NID, config.ReaderID)
	for _, server := range config.Replicas.Servers() {
		if config.ReaderID == server {
			panic(dissy.Violation{Message: "reader and bank server identities must differ"})
		}
	}
}

// Request is a root-input stream item. ID correlates retries; changing a request
// while reusing its ID is rejected. SignedRead retains its own signed request ID.
type Request struct {
	// Local correlation ID. A signed read separately carries the owner’s signed
	// request ID.
	ID string `json:"id"`
	// One of head, balance, transactions or submit.
	Kind string `json:"kind"`
	// Owner-signed authorization for an account read at a fixed height.
	Read *payment.SignedRead `json:"read,omitempty"`
	// Original owner-signed instruction for a submission.
	Payment *payment.SignedPayment `json:"payment,omitempty"`
}

// Result becomes externally visible only through persisted Party outputs.
// Queued acknowledges forwarding work, never ledger inclusion or execution.
type Result struct {
	// Local request ID at the wallet-facing port. Server replies carry the
	// derived wire ID here.
	ID string `json:"id"`
	// Selected ledger height and its agreed time on a successful head read.
	Head *payment.Head `json:"head,omitempty"`
	// Balance at the height and account in the owner’s signed read.
	Balance *payment.BalanceView `json:"balance,omitempty"`
	// Account history at the same prefix authorized by the owner.
	Transactions *payment.TransactionsView `json:"transactions,omitempty"`
	// Set when the reader has scheduled forwarding a submission to its replicas.
	Queued bool `json:"queued,omitempty"`
	// Diagnostic for a rejected operation, such as reuse of its ID with different
	// contents.
	Error string `json:"error,omitempty"`
}

// ServerRequest travels on the buffered channel. Only ReaderServer may turn
// this into a local Bank input: it checks owner authorization first.
type ServerRequest struct {
	Request
	// Target prefix for a ledger time read. For private data the server takes the
	// authoritative height from the signed claim.
	Height uint64 `json:"height"`
}

// ServerReply carries one replica's answer over its reader channel. Kind
// identifies the stage and the embedded ID correlates the answer with a
// request.
type ServerReply struct {
	Result
	// Stage answered by this replica. A head lookup uses height and time as
	// successive stages under the same request ID.
	Kind string `json:"kind"`
}

// validate checks the operation and its authorization for this network and
// reader. Only an account read returns an owner claim.
func (request Request) validate(nid string, readerID dissy.ID) (payment.ReadClaim, error) {
	if request.ID == "" {
		return payment.ReadClaim{}, fmt.Errorf("request ID is required")
	}
	switch request.Kind {
	case "head":
		if request.Read == nil && request.Payment == nil {
			return payment.ReadClaim{}, nil
		}
	case payment.ReadBalance, payment.ReadTransactions:
		if request.Read != nil && request.Payment == nil {
			claim, err := payment.VerifyReadForNetwork(nid, string(readerID), *request.Read)
			if err != nil {
				return claim, err
			}
			if claim.Operation != request.Kind {
				return claim, fmt.Errorf("signed read operation does not match request")
			}
			return claim, nil
		}
	case "submit":
		if request.Payment != nil && request.Read == nil {
			_, err := payment.VerifyForNetwork(nid, *request.Payment)
			return payment.ReadClaim{}, err
		}
	}
	return payment.ReadClaim{}, fmt.Errorf("invalid reader request")
}
