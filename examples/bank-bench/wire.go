package main

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/payment"
)

// Only the launcher uses these pipes. All inter-party protocol traffic is QUIC.
// Workers generate their own TLS private keys; the launcher certifies public keys.
type setup struct {
	Kind        string
	Directory   string
	Address     string
	Peers       map[dissy.ID]dissy.PeerConfig
	Certificate []byte
	CA          []byte
	Accounts    []string
	Batches     [][]payment.SignedPayment
}

// command is a coordinator instruction on a worker's control pipe, separate
// from protocol messages between replicas.
type command struct{ Kind string }

// report is a worker observation for the coordinator, used for setup, progress
// and completion.
type report struct {
	Kind       string   `json:"kind"`
	Party      dissy.ID `json:"party"`
	PID        int      `json:"pid,omitempty"`
	PublicKey  []byte   `json:"publicKey,omitempty"`
	Round      int      `json:"round,omitempty"`
	Height     uint64   `json:"height,omitempty"`
	Seconds    float64  `json:"seconds,omitempty"`
	GOMAXPROCS int      `json:"gomaxprocs,omitempty"`
}
