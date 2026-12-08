package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/internal/bankbench"
	"github.com/JesperBuusNielsen/dissy-course/minica"
)

const observationInterval = 5 * time.Millisecond

// runWorker hosts one replica with its own QUIC identity and storage, accepts
// coordinator commands and reports externally visible progress.
func runWorker(ctx context.Context, name string) (err error) {
	me := dissy.ID(name)
	input, output := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	key, err := minica.GenerateKey()
	if err != nil {
		return err
	}
	public, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return err
	}
	if err := output.Encode(report{Kind: "hello", Party: me, PID: os.Getpid(), PublicKey: public, GOMAXPROCS: runtime.GOMAXPROCS(0)}); err != nil {
		return err
	}
	var config setup
	if err := input.Decode(&config); err != nil {
		return err
	}
	if config.Kind != "setup" {
		return fmt.Errorf("%s expected setup", me)
	}
	ca, err := x509.ParseCertificate(config.CA)
	if err != nil {
		return err
	}
	transport, err := dissy.NewQUICTransport(dissy.QUICConfig{
		Me: me, ListenAddress: config.Address, Peers: config.Peers,
		Credentials: dissy.TLSCredentials{
			Certificate: tls.Certificate{Certificate: [][]byte{config.Certificate}, PrivateKey: key},
			TrustedCA:   ca,
		},
	})
	if err != nil {
		return err
	}
	// Defer order stops network callbacks before draining the disk writer.
	persist, err := dissy.NewPersist(filepath.Join(config.Directory, "persist"))
	if err != nil {
		_ = transport.Close()
		return err
	}
	defer func() { err = errors.Join(err, persist.Close()) }()
	defer func() { err = errors.Join(err, transport.Close()) }()
	party := bankbench.NewParty(me, config.Accounts, config.Batches)
	party.SetTransport(transport)
	if err := party.SetPersist(persist); err != nil {
		return err
	}
	scheduler := dissy.NewFIFOScheduler()
	scheduler.Attach(party)
	if err := transport.Start(); err != nil {
		return err
	}
	if err := output.Encode(report{Kind: "ready", Party: me}); err != nil {
		return err
	}
	var start command
	if err := input.Decode(&start); err != nil {
		return err
	}
	if start.Kind != "start" {
		return fmt.Errorf("%s expected start", me)
	}
	// Setup and signing are excluded; initial QUIC handshakes are included.
	begin := time.Now()
	runContext, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- scheduler.Run(runContext) }()
	defer func() {
		cancel()
		if runErr := <-done; runErr != nil && !errors.Is(runErr, context.Canceled) {
			err = errors.Join(err, runErr)
		}
	}()
	stop := make(chan error, 1)
	go func() {
		var message command
		decodeErr := input.Decode(&message)
		if decodeErr == nil && message.Kind != "stop" {
			decodeErr = fmt.Errorf("%s expected stop", me)
		}
		stop <- decodeErr
	}()
	ticker := time.NewTicker(observationInterval)
	defer ticker.Stop()
	complete := false
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-stop:
			if err == nil && !complete {
				return fmt.Errorf("%s stopped before verification completed", me)
			}
			return err
		case runErr := <-done:
			// Leave the completion value available for the cleanup above.
			done <- runErr
			return fmt.Errorf("%s scheduler stopped: %w", me, runErr)
		case <-ticker.C:
			complete, err = reportWorkerProgress(party, output, me, begin, complete)
			if err != nil {
				return err
			}
		}
	}
}

// workerOutputs is the observation interface for one party's persisted root
// outputs.
type workerOutputs interface {
	Get(dissy.ID) (dissy.Body, bool)
	Next(dissy.ID) (dissy.Body, bool)
}

// reportWorkerProgress drains published progress before announcing completion.
// A checkpoint may make another group of outputs visible between observations.
func reportWorkerProgress(party workerOutputs, output *json.Encoder, me dissy.ID, begin time.Time, complete bool) (bool, error) {
	// Sample verification first: its durable output guarantees that all earlier
	// progress outputs are visible to the subsequent drain. A checkpoint arriving
	// during that drain may make verification visible only for the next poll.
	var verified dissy.Body
	var available bool
	if !complete {
		verified, available = party.Get("verified")
	}
	for {
		body, ok := party.Next("progress")
		if !ok {
			break
		}
		progress := dissy.Unmar[bankbench.Progress](body)
		seconds := time.Since(begin).Seconds()
		if err := output.Encode(report{Kind: "progress", Party: me, Round: progress.Round, Height: progress.Height, Seconds: seconds}); err != nil {
			return complete, err
		}
	}
	if available {
		if !dissy.Unmar[bool](verified) {
			return complete, fmt.Errorf("%s final balances differ from 100", me)
		}
		if err := output.Encode(report{Kind: "complete", Party: me}); err != nil {
			return complete, err
		}
		complete = true
	}
	return complete, nil
}
