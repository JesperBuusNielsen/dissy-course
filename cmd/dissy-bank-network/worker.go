package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/internal/readeredge"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bank"
	"github.com/JesperBuusNielsen/dissy-course/protocols/reader"
	"github.com/JesperBuusNielsen/dissy-course/wallet"
)

// readyReport is a startup message from a worker to its local coordinator on standard
// output. For a reader it includes the actual bound wallet API address.
type readyReport struct {
	Kind        string   `json:"kind"`
	Party       dissy.ID `json:"party"`
	HTTPAddress string   `json:"httpAddress,omitempty"`
}

// runWorker owns one Party’s OS resources. It opens persistence, assembles the
// configured protocols, restores any checkpoint, and runs its QUIC transport and
// scheduler. A reader worker also serves wallet requests through the HTTP adapter.
func runWorker(ctx context.Context, filename string) (err error) {
	config, err := readWorker(filename)
	if err != nil {
		return err
	}
	warnTeachingKeys(os.Stderr)
	if err := os.MkdirAll(config.StateDirectory, 0700); err != nil {
		return err
	}
	unlock, err := lockWorker(config.StateDirectory)
	if err != nil {
		return err
	}
	defer unlock()
	credentials, err := config.credentials()
	if err != nil {
		return err
	}
	transport, err := dissy.NewQUICTransport(dissy.QUICConfig{
		Me: config.Party, ListenAddress: config.ListenAddress, Peers: config.Peers, Credentials: credentials,
	})
	if err != nil {
		return err
	}
	persist, err := dissy.NewPersist(config.StateDirectory)
	if err != nil {
		_ = transport.Close()
		return err
	}
	// After shutdown, stop network callbacks before draining the append writer.
	defer func() { err = errors.Join(err, persist.Close()) }()
	defer func() { err = errors.Join(err, transport.Close()) }()
	var party *dissy.Party
	if config.Role == "bank" {
		party = examples.NewBankServerParty(config.Party, bank.Config{NID: config.NID, Readers: config.Readers}, config.Replicas)
	} else {
		party = examples.NewReaderParty(reader.Config{NID: config.NID, ReaderID: config.Party, Replicas: config.Replicas})
	}
	party.SetTransport(transport)
	if err := party.SetPersist(persist); err != nil {
		return err
	}
	hasSnapshot, err := persist.HasSnapshot()
	if err != nil {
		return err
	}
	if hasSnapshot {
		if _, err := party.Restore(); err != nil {
			return err
		}
	}
	// On an orderly process stop, checkpoint all completed work. Abrupt loss is
	// still recovered from the latest completed checkpoint by the framework.
	defer func() {
		if party.Failure() == nil {
			_, snapshotErr := party.Snapshot()
			err = errors.Join(err, snapshotErr)
		}
	}()
	scheduler := dissy.NewScheduler()
	scheduler.Attach(party)
	if err := transport.Start(); err != nil {
		return err
	}
	runContext, cancel := context.WithCancel(ctx)
	defer cancel()
	observationDone := make(chan struct{})
	go func() { defer close(observationDone); observeWorker(runContext, config, party) }()
	defer func() { cancel(); <-observationDone }()
	done := make(chan error, 1)
	go func() { done <- scheduler.Run(runContext) }()
	finished := false
	defer func() {
		cancel()
		if !finished {
			if runErr := <-done; !errors.Is(runErr, context.Canceled) {
				err = errors.Join(err, runErr)
			}
		}
	}()
	var webDone <-chan error
	actualHTTP := ""
	if config.Role == "reader" {
		listener, err := net.Listen("tcp", config.HTTPAddress)
		if err != nil {
			return err
		}
		actualHTTP = listener.Addr().String()
		server := &http.Server{
			Handler:     wallet.Handler(readeredge.New(party, config.NID), ""),
			BaseContext: func(net.Listener) context.Context { return runContext },
		}
		// Closing a local HTTP wait does not retract the actor's accepted work.
		defer server.Close()
		served := make(chan error, 1)
		go func() { served <- server.Serve(listener) }()
		webDone = served
	}
	if err := json.NewEncoder(os.Stdout).Encode(readyReport{Kind: "ready", Party: config.Party, HTTPAddress: actualHTTP}); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return nil
	case runErr := <-done:
		finished = true
		if errors.Is(runErr, context.Canceled) && ctx.Err() != nil {
			return nil
		}
		if runErr == nil {
			return fmt.Errorf("%s scheduler unexpectedly stopped", config.Party)
		}
		return runErr
	case serveErr := <-webDone:
		if errors.Is(serveErr, http.ErrServerClosed) && ctx.Err() != nil {
			return nil
		}
		return serveErr
	}
}
