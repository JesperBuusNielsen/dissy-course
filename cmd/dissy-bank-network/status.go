package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/internal/crashcontrol"
	"github.com/JesperBuusNielsen/dissy-course/payment"
	"github.com/JesperBuusNielsen/dissy-course/protocols/reader"
)

// This is disposable observation data, never recovery state or a protocol
// input. The independent supervisor can read it even while this process is
// frozen. A new process starts with an unknown height until it sees a durable
// root output; "running" alone does not mean replay or catch-up has finished.
type workerStatus struct {
	PID int `json:"pid"`
	// Pairs with PID so the control agent can spot telemetry left by a previous
	// process.
	ProcessStartTicks string `json:"processStartTicks"`
	// Nil until this worker has observed a persisted head. A reported height of zero
	// is meaningful.
	Height     *uint64 `json:"height"`
	LedgerTime string  `json:"ledgerTime,omitempty"`
	// Worker wall-clock observation time. LedgerTime belongs to the selected ledger
	// height.
	ObservedAt string `json:"observedAt"`
}

// observeWorker publishes a periodic OS-side observation for the crash-board. On a bank
// replica it reads durable base status outputs. On a reader it takes the head from
// durable reader replies.
func observeWorker(ctx context.Context, config workerConfig, party *dissy.Party) {
	if config.StatusFile == "" {
		return
	}
	startTicks, err := crashcontrol.CurrentProcessStartTicks()
	if err != nil {
		fmt.Fprintf(os.Stderr, "DISSY status observation unavailable: %v\n", err)
		return
	}
	status := workerStatus{PID: os.Getpid(), ProcessStartTicks: startTicks}
	bankOutputs := party.StreamAs[payment.Head]("status")
	readerOutputs := party.StreamAs[reader.Result]("reply")
	// This timer only samples already persisted public outputs. It neither
	// drives protocol work nor suspects failure or abandons a pending request.
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if config.Role == "bank" {
			for head, ok := bankOutputs.Next(); ok; head, ok = bankOutputs.Next() {
				status.setHead(head)
			}
		} else {
			for reply, ok := readerOutputs.Next(); ok; reply, ok = readerOutputs.Next() {
				if reply.Head != nil {
					status.setHead(*reply.Head)
				}
			}
		}
		status.ObservedAt = time.Now().UTC().Format(time.RFC3339Nano)
		if err := writeWorkerStatus(config.StatusFile, status); err != nil {
			// Monitoring must not become a bank availability dependency.
			fmt.Fprintf(os.Stderr, "DISSY status observation stopped: %v\n", err)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// setHead copies the height and ledger time from one persisted observation into the
// next telemetry report.
func (status *workerStatus) setHead(head payment.Head) {
	height := head.Height
	status.Height = &height
	status.LedgerTime = ""
	if !head.TimeUTC.IsZero() {
		status.LedgerTime = head.TimeUTC.UTC().Format(time.RFC3339Nano)
	}
}

// writeWorkerStatus replaces the telemetry file in one rename so a polling agent sees a
// complete report.
func writeWorkerStatus(filename string, status workerStatus) error {
	data, err := json.Marshal(status)
	if err != nil {
		return err
	}
	// A single worker owns this file. Rename avoids a supervisor observing a
	// partial JSON write; fsync is unnecessary for disposable telemetry.
	if err := os.WriteFile(filename+".new", data, 0640); err != nil {
		return err
	}
	// Worker services use umask 0077. Give only their own group read access
	// explicitly, so the supervisor can read without DAC-bypass capabilities.
	if err := os.Chmod(filename+".new", 0640); err != nil {
		return err
	}
	return os.Rename(filename+".new", filename)
}
