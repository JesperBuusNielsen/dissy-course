package bank

import (
	"encoding/hex"
	"encoding/json"
	"math/big"
	"strings"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/payment"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// HeightRequest asks the bank for its current ordered prefix. The parent
// chooses RequestID to match the reply to its request on a repeatable stream.
type HeightRequest struct {
	// ID chosen by the local caller to match replies when several reads are outstanding.
	RequestID string `json:"requestID"`
}

// HeightReply gives this replica's height and ledger time when it handled the
// request.
type HeightReply struct {
	// Copied from the request on the parent’s GetHeight stream.
	RequestID string `json:"requestID"`
	// Number of ordered records in this replica’s current ledger prefix.
	Height uint64 `json:"height"`
	// Ledger time at Height. Height zero has the zero time.
	TimeUTC time.Time `json:"timeUTC"`
}

// BalanceRequest selects an account at an exact ledger height for the parent of
// the bank actor.
type BalanceRequest struct {
	// Caller-chosen ID echoed on the reply stream.
	RequestID string `json:"requestID"`
	// Selects the historical ledger prefix, including zero for the initial balance.
	Height uint64 `json:"height"`
	// Lowercase hexadecimal address of the account to inspect.
	Account string `json:"account"`
}

// BalanceReply carries the account balance and ledger time for the requested
// prefix.
type BalanceReply struct {
	// Echoes the caller’s ID, account and height so the result can be matched.
	BalanceRequest
	// Balance after applying the selected prefix, including any newly funded
	// outstanding payments.
	Balance *big.Int `json:"balance"`
	// Ledger time of the requested prefix, which may precede the replica’s current head.
	TimeUTC time.Time `json:"timeUTC"`
}

// TransactionsRequest selects the same historical prefix as a balance read.
type TransactionsRequest = BalanceRequest

// TransactionsReply carries account activity as of the selected prefix,
// together with that prefix's ledger time.
type TransactionsReply struct {
	// Identifies the caller’s request, account and selected prefix.
	TransactionsRequest
	// Executed, outstanding and timed-out payments as of that prefix.
	payment.AccountTransactions
	// Ledger time at the same height as all three account history lists.
	TimeUTC time.Time `json:"timeUTC"`
}

// answerReads serves the parent's read streams. It keeps future-height requests
// so they can be answered as soon as the ledger reaches them.
func (machine *Bank) answerReads(schedule *dissy.Schedule) {
	for body := range util.Inputs[dissy.Body](machine.Inputs, "GetHeight") {
		var request HeightRequest
		if json.Unmarshal(body, &request) == nil && request.RequestID != "" {
			schedule.Output("GetHeight", HeightReply{request.RequestID, machine.state.Height, machine.state.LastTimeUTC})
		}
	}
	for body := range util.Inputs[dissy.Body](machine.Inputs, "GetBalance") {
		var request BalanceRequest
		if json.Unmarshal(body, &request) == nil && request.RequestID != "" && validAccount(request.Account) {
			machine.reads = append(machine.reads, request)
		}
	}
	// A high target must not block another request whose height is ready.
	waiting := machine.reads[:0]
	for _, request := range machine.reads {
		if balance, ready := machine.state.GetBalanceAtHeight(request.Height, request.Account); ready {
			stamp, _ := machine.state.TimeAtHeight(request.Height)
			schedule.Output("GetBalance", BalanceReply{request, balance, stamp})
		} else {
			waiting = append(waiting, request)
		}
	}
	clear(machine.reads[len(waiting):])
	machine.reads = waiting
	for body := range util.Inputs[dissy.Body](machine.Inputs, "GetTransactions") {
		var request TransactionsRequest
		if json.Unmarshal(body, &request) == nil && request.RequestID != "" && validAccount(request.Account) {
			machine.transactionReads = append(machine.transactionReads, request)
		}
	}
	pending := machine.transactionReads[:0]
	for _, request := range machine.transactionReads {
		if activity, ready := machine.state.GetTransactionsAtHeight(request.Height, request.Account); ready {
			stamp, _ := machine.state.TimeAtHeight(request.Height)
			schedule.Output("GetTransactions", TransactionsReply{request, activity, stamp})
		} else {
			pending = append(pending, request)
		}
	}
	clear(machine.transactionReads[len(pending):])
	machine.transactionReads = pending
}

// validAccount recognizes the bank's lowercase hexadecimal account addresses.
func validAccount(account string) bool {
	bytes, err := hex.DecodeString(account)
	return err == nil && len(bytes) == 32 && strings.ToLower(account) == account
}
