package payment

import (
	"sync"
	"time"
)

// Head identifies a snapshot by network, ordered record count, and ledger time
// at that height. Height zero is the initial state.
type Head struct {
	// NID identifies the bank whose history is being read.
	NID string `json:"nid"`
	// Height counts ordered records in the snapshot.
	Height uint64 `json:"height"`
	// TimeUTC is the ledger time at Height. It changes only when the ordering
	// layer delivers a record.
	TimeUTC time.Time `json:"timeUTC"`
}

// BalanceView reports an account balance with the exact ledger head at which
// the backend read it.
type BalanceView struct {
	Head
	Address string `json:"address"`
	Balance string `json:"balance"` // Decimal text preserves arbitrary-size balances in browsers.
}

// TransactionsView reports one account's history as of the included ledger
// head.
type TransactionsView struct {
	Head
	Address string `json:"address"`
	AccountTransactions
}

// Receipt describes the payment's current status at Height. A retry never
// orders it again; a formerly outstanding payment may have executed or timed out.
type Receipt struct {
	Transaction Transaction `json:"transaction"`
	// Height is the ledger head when this receipt was issued, including when a
	// client asks again about an earlier instruction.
	Height uint64 `json:"height"`
	// TimeUTC is the ledger time at that receipt height.
	TimeUTC time.Time `json:"timeUTC"`
	// Status is outstanding, executed, or timedOut according to the
	// instruction's record at Height.
	Status string `json:"status"`
	// SenderBalance and ReceiverBalance are decimal balances at Height in the
	// trusted dummy ledger.
	SenderBalance   string `json:"senderBalance"`
	ReceiverBalance string `json:"receiverBalance"`
}

// Ledger is the disposable, fully trusted ordering adapter used by the dummy
// edge. All account transitions and historical reads use the same State as Bank.
// There is no persistence: constructing a new Ledger starts a fresh system.
type Ledger struct {
	// mu serializes dummy submissions and reads so an HTTP client observes
	// whole settlement steps.
	mu    sync.Mutex
	state State
	// now supplies local UTC for dummy ordering. A nil clock uses time.Now.
	now func() time.Time
}

// NewLedger creates the empty in-memory teaching bank with the default initial
// balance for every account.
func NewLedger() *Ledger { return &Ledger{} }

// Head returns the latest complete dummy ledger step for the requested network.
func (ledger *Ledger) Head(nid string) (Head, error) {
	if nid != NetworkID {
		return Head{}, ErrNetwork
	}
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	return Head{nid, ledger.state.Height, ledger.state.LastTimeUTC}, nil
}

// BalanceAtHeight returns the account balance after the first height ordered
// records, or ErrFutureHeight if the dummy has not reached that height.
func (ledger *Ledger) BalanceAtHeight(nid, address string, height uint64) (BalanceView, error) {
	if err := validRead(nid, address); err != nil {
		return BalanceView{}, err
	}
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	balance, ready := ledger.state.GetBalanceAtHeight(height, address)
	if !ready {
		return BalanceView{}, ErrFutureHeight
	}
	stamp, _ := ledger.state.TimeAtHeight(height)
	return BalanceView{Head{nid, height, stamp}, address, balance.String()}, nil
}

// TransactionsAtHeight asks the shared engine for the account's activity at a
// single historical height.
func (ledger *Ledger) TransactionsAtHeight(nid, address string, height uint64) (TransactionsView, error) {
	if err := validRead(nid, address); err != nil {
		return TransactionsView{}, err
	}
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	activity, ready := ledger.state.GetTransactionsAtHeight(height, address)
	if !ready {
		return TransactionsView{}, ErrFutureHeight
	}
	stamp, _ := ledger.state.TimeAtHeight(height)
	return TransactionsView{Head{nid, height, stamp}, address, activity}, nil
}

// validRead checks the dummy network name and the spelling of an account
// address.
func validRead(nid, address string) error {
	if nid != NetworkID {
		return ErrNetwork
	}
	if !lowerHex(address, 32) {
		return ErrInvalidAddress
	}
	return nil
}

// Submit verifies the owner's original signed payment before passing the
// authenticated instruction to Apply.
func (ledger *Ledger) Submit(signed SignedPayment) (Receipt, error) {
	verified, err := Verify(signed)
	if err != nil {
		return Receipt{}, err
	}
	return ledger.Apply(verified)
}

// Apply gives a newly accepted payment a nondecreasing local UTC timestamp and
// orders it immediately. Retrying an accepted instruction returns its current
// receipt.
func (ledger *Ledger) Apply(verified VerifiedTransaction) (Receipt, error) {
	if !verified.verified {
		return Receipt{}, ErrInvalidTransaction
	}
	transaction := verified.Transaction()
	if transaction.NID != NetworkID {
		return Receipt{}, ErrNetwork
	}
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	if _, exists := ledger.state.TransactionRecordFor(transaction); !exists {
		now := ledger.now
		if now == nil {
			now = time.Now
		}
		stamp := now().UTC()
		if stamp.Before(ledger.state.LastTimeUTC) {
			stamp = ledger.state.LastTimeUTC
		}
		ledger.state.ApplyOrdered(&transaction, stamp)
	}
	record, _ := ledger.state.TransactionRecordFor(transaction)
	status := "outstanding"
	if record.ExecutedHeight != 0 {
		status = "executed"
	} else if record.TimedOutHeight != 0 {
		status = "timedOut"
	}
	sender, _ := ledger.state.GetBalanceAtHeight(ledger.state.Height, transaction.Sender)
	receiver, _ := ledger.state.GetBalanceAtHeight(ledger.state.Height, transaction.Receiver)
	return Receipt{transaction, ledger.state.Height, ledger.state.LastTimeUTC, status, sender.String(), receiver.String()}, nil
}
