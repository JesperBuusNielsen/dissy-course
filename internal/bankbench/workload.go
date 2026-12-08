// Package bankbench supplies the ordinary bank workload for the QUIC benchmark.
// Key generation, signing, process management, and clocks stay outside Actors.
package bankbench

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/payment"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bank"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bracha"
	"github.com/JesperBuusNielsen/dissy-course/protocols/tob"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// Workload contains only addresses and already signed payments. Each server gets
// one batch per round; private signing keys are discarded after Generate.
type Workload struct {
	// Ring of accounts for which the base actor later checks settlement.
	Accounts []string `json:"accounts"`
	// Indexed by replica, then benchmark round. Each entry is one replica’s slice of
	// signed payments for that round.
	Batches [4][][]payment.SignedPayment `json:"batches"`
}

// Progress is emitted after the local bank considers a round's target number
// of ordered records, independently of whether their payments execute.
// The external driver timestamps this output when it becomes persistent.
type Progress struct {
	Round  int    `json:"round"`
	Height uint64 `json:"height"`
}

// Generate prepares four equal groups. Party p sends one unit from every
// account in group p to its counterpart in group (p+1) mod 4 in every round.
func Generate(rounds, accountsPerGroup int) (Workload, error) {
	if rounds <= 0 || accountsPerGroup <= 0 {
		return Workload{}, fmt.Errorf("rounds and accounts per group must be positive")
	}
	keys := make([]*ecdsa.PrivateKey, 4*accountsPerGroup)
	publicKeys := make([]string, len(keys))
	workload := Workload{Accounts: make([]string, len(keys))}
	for i := range keys {
		key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
		if err != nil {
			return Workload{}, err
		}
		keys[i] = key
		publicKeys[i] = hex.EncodeToString(elliptic.Marshal(key.Curve, key.X, key.Y))
		workload.Accounts[i], err = payment.Address(publicKeys[i])
		if err != nil {
			return Workload{}, err
		}
	}
	for party := range workload.Batches {
		workload.Batches[party] = make([][]payment.SignedPayment, rounds)
		for round := range rounds {
			batch := make([]payment.SignedPayment, accountsPerGroup)
			for offset := range accountsPerGroup {
				sender := party*accountsPerGroup + offset
				receiver := ((party+1)%4)*accountsPerGroup + offset
				value, err := sign(keys[sender], publicKeys[sender], workload.Accounts[sender], workload.Accounts[receiver])
				if err != nil {
					return Workload{}, err
				}
				batch[offset] = value
			}
			workload.Batches[party][round] = batch
		}
	}
	return workload, nil
}

// sign creates one wallet-format transfer before the benchmark starts. The prepared
// workload can be replayed without running a wallet or retaining its signing keys.
func sign(key *ecdsa.PrivateKey, publicKey, sender, receiver string) (payment.SignedPayment, error) {
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return payment.SignedPayment{}, err
	}
	transaction := payment.Transaction{
		NID: bank.NetworkID, Sender: sender, Receiver: receiver,
		Amount: 1, Nonce: hex.EncodeToString(nonce[:]),
		ValidUntil: time.Now().UTC().Add(payment.DefaultValidity),
	}
	body, err := payment.SigningBytesForNetwork(bank.NetworkID, transaction)
	if err != nil {
		return payment.SignedPayment{}, err
	}
	digest := sha512.Sum384(body)
	r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		return payment.SignedPayment{}, err
	}
	var signature [96]byte
	r.FillBytes(signature[:48])
	s.FillBytes(signature[48:])
	return payment.SignedPayment{Payload: body, PublicKey: publicKey, Signature: hex.EncodeToString(signature[:])}, nil
}

// NewParty attaches the benchmark root and the unchanged bank/TOB/Bracha stack.
// Transport, persistence, and scheduling belong to the process driver. The
// factory retains detached signed inputs so replay reconstructs the same run.
func NewParty(me dissy.ID, accounts []string, batches [][]payment.SignedPayment) *dissy.Party {
	if !slices.Contains([]dissy.ID{"P1", "P2", "P3", "P4"}, me) || len(accounts) == 0 || len(accounts)%4 != 0 || len(batches) == 0 {
		panic(dissy.Violation{Message: "bank benchmark needs P1 through P4, four equal account groups, and at least one round"})
	}
	accounts = slices.Clone(accounts)
	frozen := make([][]payment.SignedPayment, len(batches))
	for round, batch := range batches {
		if len(batch) != len(accounts)/4 {
			panic(dissy.Violation{Message: "bank benchmark batch must contain one payment per account in its group"})
		}
		frozen[round] = slices.Clone(batch)
	}
	library := dissy.NewLibrary()
	library.RegisterFactory("base", func() *application {
		return &application{accounts: accounts, batches: frozen}
	})
	library.Register[bank.Bank]()
	library.Register[tob.FourBracha]("TOB")
	library.Register[bracha.Bracha4]()
	return dissy.NewParty(me, library)
}

// application is the benchmark’s base actor on one replica. It supplies signed inputs
// to its Bank child and checks the child’s public replies at known heights, just as a
// protocol client would.
type application struct {
	dissy.Ports
	started  dissy.Once
	accounts []string
	// Only this replica’s batches are submitted here. Each of the four replicas
	// supplies its own part of the ring.
	batches [][]payment.SignedPayment
	round   int
	// Number of accounts whose final transaction lists passed verification.
	checked int
}

// Activate submits the first batch, uses fixed-height balance replies to advance
// rounds, then verifies each account’s final balance and activity. The process driver
// can observe its progress and verified outputs.
func (machine *application) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("bank", "Bank")
		schedule.Input("bank", "config", bank.Config{NID: bank.NetworkID})
		machine.submitRound(schedule)
	}
	for reply := range util.Outputs[bank.BalanceReply](machine.Outputs, "bank", "GetBalance") {
		if reply.RequestID == "round" {
			if reply.Height != machine.targetHeight() {
				panic(dissy.Violation{Message: "bank benchmark received the wrong round height"})
			}
			schedule.Output("progress", Progress{Round: machine.round, Height: reply.Height})
			if machine.round < len(machine.batches) {
				machine.submitRound(schedule)
			} else {
				for index, account := range machine.accounts {
					schedule.Input("bank", "GetBalance", bank.BalanceRequest{
						RequestID: strconv.Itoa(index), Height: machine.targetHeight(), Account: account,
					})
				}
			}
			continue
		}
		if reply.Balance == nil || reply.Balance.Cmp(new(big.Int).SetUint64(payment.InitialBalance)) != 0 {
			panic(dissy.Violation{Message: fmt.Sprintf("bank benchmark account %s did not finish at 100", reply.Account)})
		}
		// A ring whose payments all expired also ends at 100. Check that each
		// account's expected transfers actually executed at this same height.
		schedule.Input("bank", "GetTransactions", reply.BalanceRequest)
	}
	for reply := range util.Outputs[bank.TransactionsReply](machine.Outputs, "bank", "GetTransactions") {
		machine.checkActivity(reply)
		machine.checked++
		if machine.checked == len(machine.accounts) {
			schedule.Input("bank", "GetHeight", bank.HeightRequest{RequestID: "final"})
		}
	}
	for reply := range util.Outputs[bank.HeightReply](machine.Outputs, "bank", "GetHeight") {
		if reply.Height != machine.targetHeight() {
			panic(dissy.Violation{Message: "bank benchmark final height differs from its transaction count"})
		}
		schedule.Output("verified", true)
	}
}

// checkActivity checks that the account actually sent and received its expected
// payments. The final balance alone cannot distinguish a completed ring of payments
// from a ring in which none executed.
func (machine *application) checkActivity(reply bank.TransactionsReply) {
	if reply.Height != machine.targetHeight() || len(reply.Outstanding) != 0 || len(reply.TimedOut) != 0 {
		panic(dissy.Violation{Message: fmt.Sprintf("bank benchmark account %s has incomplete or timed-out payments", reply.Account)})
	}
	index := slices.Index(machine.accounts, reply.Account)
	if index < 0 || reply.RequestID != strconv.Itoa(index) {
		panic(dissy.Violation{Message: "bank benchmark received activity for the wrong account"})
	}
	group := len(machine.accounts) / 4
	next := machine.accounts[(index+group)%len(machine.accounts)]
	previous := machine.accounts[(index+3*group)%len(machine.accounts)]
	incoming, outgoing := 0, 0
	for _, record := range reply.Executed {
		tx := record.Transaction
		if tx.Amount != 1 {
			panic(dissy.Violation{Message: "bank benchmark executed an unexpected payment amount"})
		}
		switch {
		case tx.Sender == reply.Account && tx.Receiver == next:
			outgoing++
		case tx.Sender == previous && tx.Receiver == reply.Account:
			incoming++
		default:
			panic(dissy.Violation{Message: "bank benchmark executed a payment outside the expected ring"})
		}
	}
	if incoming != len(machine.batches) || outgoing != len(machine.batches) {
		panic(dissy.Violation{Message: fmt.Sprintf("bank benchmark account %s executed %d incoming and %d outgoing payments, expected %d each", reply.Account, incoming, outgoing, len(machine.batches))})
	}
}

// submitRound gives this replica’s next signed batch to its Bank child and requests a
// balance at the height expected after all replicas’ batches.
func (machine *application) submitRound(schedule *dissy.Schedule) {
	for _, transaction := range machine.batches[machine.round] {
		schedule.Input("bank", "ingress", transaction)
	}
	machine.round++
	// A retained future-height read wakes this root without polling the actor.
	schedule.Input("bank", "GetBalance", bank.BalanceRequest{
		RequestID: "round", Height: machine.targetHeight(), Account: machine.accounts[0],
	})
}

// targetHeight counts the payments from every account over the rounds submitted so far.
func (machine *application) targetHeight() uint64 {
	return uint64(machine.round) * uint64(len(machine.accounts))
}
