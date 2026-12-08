package examples

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha512"
	"encoding/hex"
	"time"

	"github.com/JesperBuusNielsen/dissy-course/payment"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bank"
)

// This is client-side example setup, never part of an Actor activation.
// Only signed payments and account addresses enter the replicated computation.
type bankExampleAccount struct {
	key                *ecdsa.PrivateKey
	publicKey, address string
}

// newBankScenario prepares the accounts and signed payments used by the
// replicated-bank demonstration.
func newBankScenario() (bankScenario, error) {
	accounts := make([]bankExampleAccount, 5)
	for i := range accounts {
		key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
		if err != nil {
			return bankScenario{}, err
		}
		publicKey := hex.EncodeToString(elliptic.Marshal(key.Curve, key.X, key.Y))
		address, err := payment.Address(publicKey)
		if err != nil {
			return bankScenario{}, err
		}
		accounts[i] = bankExampleAccount{key, publicKey, address}
	}
	// All accounts start at 100. A->B waits; C->A funds the older A->B.
	// A->D then waits until E->A arrives in the next phase.
	var signed []payment.SignedPayment
	for _, transfer := range [][3]int{{0, 1, 150}, {2, 0, 100}, {0, 3, 100}, {4, 0, 100}} {
		value, err := accounts[transfer[0]].sign(accounts[transfer[1]].address, uint64(transfer[2]))
		if err != nil {
			return bankScenario{}, err
		}
		signed = append(signed, value)
	}
	return bankScenario{accounts[0].address, signed[:3], signed[3]}, nil
}

// sign constructs one payment outside the actors, ready to be supplied as an
// ordinary signed input.
func (account bankExampleAccount) sign(receiver string, amount uint64) (payment.SignedPayment, error) {
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return payment.SignedPayment{}, err
	}
	transaction := payment.Transaction{
		NID: bank.NetworkID, Sender: account.address, Receiver: receiver,
		Amount: amount, Nonce: hex.EncodeToString(nonce[:]),
		ValidUntil: time.Now().UTC().Add(payment.DefaultValidity),
	}
	body, err := payment.SigningBytesForNetwork(bank.NetworkID, transaction)
	if err != nil {
		return payment.SignedPayment{}, err
	}
	digest := sha512.Sum384(body)
	r, s, err := ecdsa.Sign(rand.Reader, account.key, digest[:])
	if err != nil {
		return payment.SignedPayment{}, err
	}
	var signature [96]byte
	r.FillBytes(signature[:48])
	s.FillBytes(signature[48:])
	return payment.SignedPayment{Payload: body, PublicKey: account.publicKey, Signature: hex.EncodeToString(signature[:])}, nil
}
