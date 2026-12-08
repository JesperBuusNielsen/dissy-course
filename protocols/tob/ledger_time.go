package tob

import (
	"slices"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// Timestamp construction is kept outside the bank chapter's snippets. The
// later Choice discussion can explain these helpers without changing TOB's flow.
func (machine *FourBracha) makeProposal(schedule *dissy.Schedule, transactions []Transaction) Proposal {
	return newProposal(schedule, machine.broadcastID(machine.Me()), transactions, machine.lastTime)
}

// mergeProposals is called only with all four broadcasts, in party order.
// Decode against the preceding ledger time before updating it, including when
// every list is empty. An empty phase advances TOB's time but emits no records.
func (machine *FourBracha) mergeProposals(proposals []dissy.Body) []Transaction {
	transactions, stamp := proposalContents(proposals, machine.lastTime, secondHighest)
	machine.lastTime = stamp
	return stampTransactions(transactions, stamp)
}

// newProposal samples UTC through a recorded choice so replay uses the same
// stamp. The preceding ledger time is its lower bound.
func newProposal(schedule *dissy.Schedule, id dissy.ID, transactions []Transaction, lastTime time.Time) Proposal {
	now := util.NowUTC(schedule, id)
	return Proposal{transactions, later(now, lastTime)}
}

// makeProposal freezes the current payment list and time together for the
// lifetime of this candidate.
func (machine *ThreeBracha) makeProposal(schedule *dissy.Schedule) Proposal {
	// Freeze a list, including [] rather than null. A held head is never resampled.
	transactions := append([]Transaction{}, machine.pending...)
	return newProposal(schedule, machine.candidateID(machine.Me()), transactions, machine.lastTime)
}

// mergeProposals assigns one ledger time to the selected payments, including
// when a candidate was first broadcast in an earlier round.
func (machine *ThreeBracha) mergeProposals(proposals []dissy.Body) []Transaction {
	transactions, stamp := proposalContents(proposals, machine.lastTime, secondHighest)
	// A carried head can be older than the last selection's agreed ledger time.
	machine.lastTime = later(machine.lastTime, stamp)
	return stampTransactions(transactions, machine.lastTime)
}

// proposalContents concatenates the decoded batches in the caller's agreed
// order and applies that protocol's rule for choosing a ledger time.
func proposalContents(proposals []dissy.Body, lastTime time.Time, chooseStamp func([]time.Time) time.Time) ([]Transaction, time.Time) {
	var transactions []Transaction
	var stamps []time.Time
	for _, proposal := range proposals {
		batch := decodeProposal(proposal, lastTime)
		transactions = append(transactions, batch.Transactions...)
		stamps = append(stamps, batch.Stamp)
	}
	return transactions, chooseStamp(stamps)
}

// stampTransactions attaches the agreed ordering time to each payment envelope.
// The client's signed bytes remain intact.
func stampTransactions(transactions []Transaction, stamp time.Time) []Transaction {
	for index := range transactions {
		transactions[index].TimeUTC = stamp
	}
	return transactions
}

// secondHighest selects the four-party protocol's timestamp from its three or
// four selected stamps, sorting the supplied slice in place.
func secondHighest(stamps []time.Time) time.Time {
	if len(stamps) != 3 && len(stamps) != 4 {
		return time.Time{}
	}
	slices.SortFunc(stamps, time.Time.Compare)
	return stamps[len(stamps)-2]
}

// later returns the later of two instants for the ledger's monotone time bound.
func later(first, second time.Time) time.Time {
	if first.Before(second) {
		return second
	}
	return first
}
