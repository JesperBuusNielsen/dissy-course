package payment

import (
	"cmp"
	"container/heap"
	"math/big"
	"slices"
	"time"
)

// State is the shared deterministic account engine for the dummy edge and Bank.
// Its zero value is ready to use; every account initially has 100. The caller
// authenticates each transaction and supplies its ordered ledger time. One call
// to ApplyOrdered, including its full settlement cascade, is one ledger step.
type State struct {
	// Height counts every record the ordering layer has supplied, including a
	// rejected or duplicate instruction.
	Height uint64
	// LastTimeUTC is the timestamp supplied with the most recent ordered
	// record. Settlement uses this ledger time to expire payments.
	LastTimeUTC time.Time

	// seen indexes authenticated instructions by all decoded transaction
	// fields. Retries with another encoding or signature can identify the same
	// payment.
	seen     map[Transaction]*transactionEntry
	accounts map[string]*accountState
	// candidates collects funded payments across accounts so settlement can try
	// the oldest instruction first.
	candidates transactionQueue
	executed   []*transactionEntry
	// times records the ledger timestamp at every positive height, including
	// duplicate or rejected inputs.
	times []time.Time
}

// TransactionRecord preserves ordering, execution, and timeout history.
// TimeUTC is the original ledger time, not an execution time. A timeout records
// the height and ledger time which observed it, not the payment's deadline.
type TransactionRecord struct {
	Transaction Transaction `json:"transaction"`
	// TimeUTC is the ledger time assigned when the ordering layer delivered
	// this instruction.
	TimeUTC time.Time `json:"timeUTC"`
	// OrderedHeight is the instruction's original position in the total order.
	OrderedHeight uint64 `json:"orderedHeight"`
	// ExecutedHeight is the ledger step at which funds became available and the
	// payment executed. Zero means it has not executed.
	ExecutedHeight uint64 `json:"executedHeight"`
	// ExecutionIndex is the global execution sequence number. Several
	// previously unfunded payments can execute at the same height.
	ExecutionIndex uint64 `json:"executionIndex"`
	// TimedOutHeight records when the ledger first observed that the deadline
	// had passed. Zero means no timeout.
	TimedOutHeight uint64 `json:"timedOutHeight"`
	// TimedOutTimeUTC is the ledger time at TimedOutHeight. The signed deadline
	// may have passed earlier.
	TimedOutTimeUTC time.Time `json:"timedOutTimeUTC,omitzero"`
}

// AccountTransactions is an account's activity at one requested height.
// Executed includes incoming and outgoing payments in execution order (a
// self-payment once). Outstanding and TimedOut include only outgoing payments;
// their orders are original ordering and timeout height, respectively.
type AccountTransactions struct {
	// Executed includes this account's incoming and outgoing payments in
	// execution order.
	Executed []TransactionRecord `json:"executed"`
	// Outstanding includes the outgoing instructions still awaiting funds at
	// the selected height, oldest ordered first.
	Outstanding []TransactionRecord `json:"outstanding"`
	// TimedOut includes the outgoing instructions that expired by the selected
	// height, sorted by timeout height then original ordering height.
	TimedOut []TransactionRecord `json:"timedOut"`
}

// transactionEntry is the shared record referenced by the sender's pending
// list, both accounts' execution histories, and the settlement queue.
type transactionEntry struct {
	TransactionRecord
	// queued prevents two entries for the same payment in the candidate heap.
	queued bool
}

// accountState indexes the ledger history needed to answer one account's reads
// and to reconsider its outgoing payments when funds arrive.
type accountState struct {
	history []balanceAtHeight
	// outgoing retains every instruction ordered from this account for
	// historical reads.
	outgoing []*transactionEntry
	// pending contains the outgoing instructions still eligible for execution.
	pending []*transactionEntry
	// executed contains incoming and outgoing payments in execution order, with
	// a self-payment recorded once.
	executed []*transactionEntry
}

// balanceAtHeight records the final balance of an account at a height where its
// balance changed.
type balanceAtHeight struct {
	height  uint64
	balance *big.Int
}

// ApplyOrdered counts every ordered record, even a duplicate or invalid one.
// Pass nil for a rejected transaction. First expire Outstanding against the
// new ledger time. A new authenticated transaction then times out or enters
// Outstanding; globally oldest funded payments execute until none is funded.
// Expose this height only after the method returns.
func (state *State) ApplyOrdered(transaction *Transaction, stamp time.Time) {
	state.Height++
	state.LastTimeUTC = stamp.Round(0).UTC()
	state.times = append(state.times, state.LastTimeUTC)
	state.expireOutstanding()
	if transaction == nil {
		return
	}
	value := normalizedTransaction(*transaction)
	if state.seen[value] != nil {
		return
	}
	if state.seen == nil {
		state.seen = make(map[Transaction]*transactionEntry)
	}
	entry := &transactionEntry{TransactionRecord: TransactionRecord{
		Transaction: value, TimeUTC: state.LastTimeUTC, OrderedHeight: state.Height,
	}}
	state.seen[value] = entry
	account := state.account(value.Sender)
	account.outgoing = append(account.outgoing, entry)
	if value.ValidUntil.Before(state.LastTimeUTC) {
		state.timeOut(entry)
		return
	}
	account.pending = append(account.pending, entry)
	state.offer(entry)
	state.Settle()
}

// normalizedTransaction puts equivalent deadlines in the same UTC
// representation before using the instruction as a map key.
func normalizedTransaction(transaction Transaction) Transaction {
	transaction.ValidUntil = transaction.ValidUntil.Round(0).UTC()
	return transaction
}

// expireOutstanding removes pending payments whose deadline is strictly earlier
// than the new ledger time. A payment remains eligible at its deadline.
func (state *State) expireOutstanding() {
	// Marking independent entries does not depend on account-map iteration.
	// Historical views sort timeouts by height, then original ordering.
	for _, account := range state.accounts {
		account.pending = slices.DeleteFunc(account.pending, func(entry *transactionEntry) bool {
			if !entry.Transaction.ValidUntil.Before(state.LastTimeUTC) {
				return false
			}
			state.timeOut(entry)
			return true
		})
	}
}

// timeOut records the ledger step that observed an expired instruction.
func (state *State) timeOut(entry *transactionEntry) {
	entry.TimedOutHeight = state.Height
	entry.TimedOutTimeUTC = state.LastTimeUTC
}

// Settle always chooses the globally oldest currently funded payment. Account
// indexes find candidates when money arrives; the queue preserves global order.
// Recheck funds because an earlier execution may have spent the same balance.
// DISSYF SNIPPET BankSettle BEGIN
func (state *State) Settle() {
	for state.candidates.Len() != 0 {
		entry := heap.Pop(&state.candidates).(*transactionEntry)
		entry.queued = false
		if !state.isFunded(entry.Transaction) {
			continue
		}
		state.execute(entry)
		for _, pending := range state.account(entry.Transaction.Receiver).pending {
			state.offer(pending)
		}
	}
}

// DISSYF SNIPPET BankSettle END

// GetBalanceAtHeight returns a detached balance after h complete ledger steps.
// A future height is not ready; callers may retain that read until it is ready.
func (state *State) GetBalanceAtHeight(h uint64, account string) (*big.Int, bool) {
	if h > state.Height {
		return nil, false
	}
	if record := state.accounts[account]; record != nil {
		for i := len(record.history) - 1; i >= 0; i-- {
			if record.history[i].height <= h {
				return new(big.Int).Set(record.history[i].balance), true
			}
		}
	}
	return new(big.Int).SetUint64(InitialBalance), true
}

// TimeAtHeight returns the ordered ledger time at h; height zero has no time.
func (state *State) TimeAtHeight(h uint64) (time.Time, bool) {
	if h > state.Height {
		return time.Time{}, false
	}
	if h == 0 {
		return time.Time{}, true
	}
	return state.times[h-1], true
}

// GetTransactionsAtHeight returns detached activity at h. An instruction that
// executes or times out later still appears Outstanding at h, without future
// execution or timeout data.
func (state *State) GetTransactionsAtHeight(h uint64, account string) (AccountTransactions, bool) {
	result := AccountTransactions{Executed: []TransactionRecord{}, Outstanding: []TransactionRecord{}, TimedOut: []TransactionRecord{}}
	if h > state.Height {
		return result, false
	}
	if record := state.accounts[account]; record != nil {
		for _, entry := range record.executed {
			if entry.ExecutedHeight > h {
				break
			}
			result.Executed = append(result.Executed, entry.TransactionRecord)
		}
		for _, entry := range record.outgoing {
			if entry.OrderedHeight > h {
				break
			}
			if entry.ExecutedHeight == 0 || entry.ExecutedHeight > h {
				past := entry.TransactionRecord
				if past.TimedOutHeight != 0 && past.TimedOutHeight <= h {
					result.TimedOut = append(result.TimedOut, past)
					continue
				}
				past.ExecutedHeight, past.ExecutionIndex = 0, 0
				past.TimedOutHeight, past.TimedOutTimeUTC = 0, time.Time{}
				result.Outstanding = append(result.Outstanding, past)
			}
		}
	}
	slices.SortFunc(result.TimedOut, func(first, second TransactionRecord) int {
		if order := cmp.Compare(first.TimedOutHeight, second.TimedOutHeight); order != 0 {
			return order
		}
		return cmp.Compare(first.OrderedHeight, second.OrderedHeight)
	})
	return result, true
}

// TransactionRecordFor returns the first admission and current execution
// metadata for one authenticated instruction. Signature bytes are not identity.
func (state *State) TransactionRecordFor(transaction Transaction) (TransactionRecord, bool) {
	if entry := state.seen[normalizedTransaction(transaction)]; entry != nil {
		return entry.TransactionRecord, true
	}
	return TransactionRecord{}, false
}

// Transactions returns the instructions that executed, in execution order.
func (state *State) Transactions() []Transaction {
	result := make([]Transaction, len(state.executed))
	for index, entry := range state.executed {
		result[index] = entry.Transaction
	}
	return result
}

// account returns the named account's indexes, allocating them on first use.
func (state *State) account(name string) *accountState {
	if state.accounts == nil {
		state.accounts = make(map[string]*accountState)
	}
	if state.accounts[name] == nil {
		state.accounts[name] = &accountState{}
	}
	return state.accounts[name]
}

// offer adds a funded outstanding payment to the global candidate queue once.
func (state *State) offer(entry *transactionEntry) {
	if !entry.queued && entry.ExecutedHeight == 0 && entry.TimedOutHeight == 0 && state.isFunded(entry.Transaction) {
		entry.queued = true
		heap.Push(&state.candidates, entry)
	}
}

// isFunded tests whether the sender could pay this amount at the current stage
// of settlement.
func (state *State) isFunded(transaction Transaction) bool {
	balance, _ := state.GetBalanceAtHeight(state.Height, transaction.Sender)
	return balance.Cmp(new(big.Int).SetUint64(transaction.Amount)) >= 0
}

// execute records the payment in execution order and applies the two balance
// changes. A self-payment appears once in its account's history.
func (state *State) execute(entry *transactionEntry) {
	transaction := entry.Transaction
	entry.ExecutedHeight = state.Height
	entry.ExecutionIndex = uint64(len(state.executed) + 1)
	state.executed = append(state.executed, entry)
	source := state.account(transaction.Sender)
	source.executed = append(source.executed, entry)
	source.pending = slices.DeleteFunc(source.pending, func(pending *transactionEntry) bool { return pending == entry })
	if transaction.Sender == transaction.Receiver {
		return // A funded self-payment executes without changing a balance.
	}
	state.account(transaction.Receiver).executed = append(state.account(transaction.Receiver).executed, entry)
	sender, _ := state.GetBalanceAtHeight(state.Height, transaction.Sender)
	receiver, _ := state.GetBalanceAtHeight(state.Height, transaction.Receiver)
	amount := new(big.Int).SetUint64(transaction.Amount)
	state.recordBalance(transaction.Sender, sender.Sub(sender, amount))
	state.recordBalance(transaction.Receiver, receiver.Add(receiver, amount))
}

// recordBalance retains one final balance per account at a height, even if a
// settlement cascade changes the account several times.
func (state *State) recordBalance(name string, balance *big.Int) {
	account := state.account(name)
	change := balanceAtHeight{state.Height, new(big.Int).Set(balance)}
	if n := len(account.history); n != 0 && account.history[n-1].height == state.Height {
		account.history[n-1] = change
	} else {
		account.history = append(account.history, change)
	}
}

// transactionQueue is a min-heap in original global ordering order. Ordered
// heights are unique, so its comparison never depends on account-map iteration.
type transactionQueue []*transactionEntry

// Len gives the heap the number of settlement candidates.
func (queue transactionQueue) Len() int { return len(queue) }

// Less gives the oldest ordered instruction priority across all accounts.
func (queue transactionQueue) Less(i, j int) bool {
	return queue[i].OrderedHeight < queue[j].OrderedHeight
}

// Swap exchanges two candidate positions during heap maintenance.
func (queue transactionQueue) Swap(i, j int) { queue[i], queue[j] = queue[j], queue[i] }

// Push appends the candidate supplied by container/heap.
func (queue *transactionQueue) Push(value any) {
	*queue = append(*queue, value.(*transactionEntry))
}

// Pop removes the final element after container/heap has moved the oldest
// candidate there.
func (queue *transactionQueue) Pop() any {
	old := *queue
	last := old[len(old)-1]
	old[len(old)-1] = nil
	*queue = old[:len(old)-1]
	return last
}
