package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/internal/bankbench"
	"github.com/JesperBuusNielsen/dissy-course/minica"
	"github.com/JesperBuusNielsen/dissy-course/protocols/tob"
)

// workerProcess is the coordinator's handle for a separate OS process running
// one bank replica.
type workerProcess struct {
	id    dissy.ID
	input io.WriteCloser
	send  *json.Encoder
	exit  chan error
}

// workerEvent brings one worker report or a control-pipe error back to the
// coordinator.
type workerEvent struct {
	report report
	err    error
}

// result describes the workload and host and records each replica's observed
// progress for the benchmark output.
type result struct {
	StartedAt          time.Time        `json:"startedAt"`
	GoVersion          string           `json:"goVersion"`
	OS                 string           `json:"os"`
	Architecture       string           `json:"architecture"`
	CPUs               int              `json:"cpus"`
	Rounds             int              `json:"rounds"`
	AccountsPerGroup   int              `json:"accountsPerGroup"`
	Accounts           int              `json:"accounts"`
	Transactions       int              `json:"transactions"`
	PollMilliseconds   int64            `json:"pollMilliseconds"`
	MaxProposalBytes   int              `json:"maxProposalBytes"`
	MaxBrachaBodyBytes int              `json:"maxBrachaBodyBytes"`
	Workers            []report         `json:"workers"`
	Observations       [][4]float64     `json:"cumulativeSeconds"`
	LogBytes           map[string]int64 `json:"logBytes"`
	Measurement        string           `json:"measurement"`
}

// runBenchmark prepares the workload, launches four replica processes and
// collects their observations. The coordinator's pipes carry setup and
// measurements.
func runBenchmark(parent context.Context, rounds, group int, directory string) (err error) {
	if directory == "" {
		directory, err = os.MkdirTemp("", "dissy-bank-bench-")
	} else {
		directory, err = filepath.Abs(directory)
		if err == nil {
			err = os.Mkdir(directory, 0700) // Never overwrite a previous run.
		}
	}
	if err != nil {
		return err
	}
	fmt.Printf("Results and per-server recovery logs: %s\n", directory)
	fmt.Printf("Preparing %d signed payments across %d accounts (outside timing)...\n", 4*rounds*group, 4*group)
	workload, err := bankbench.Generate(rounds, group)
	if err != nil {
		return err
	}
	ca, err := minica.New()
	if err != nil {
		return err
	}
	addresses, err := localAddresses()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	events := make(chan workerEvent, 128)
	var workers []*workerProcess
	defer func() {
		cancel()
		for _, worker := range workers {
			_ = worker.input.Close()
			<-worker.exit
		}
	}()
	for i := range 4 {
		id := dissy.ID(fmt.Sprintf("P%d", i+1))
		worker, err := launchWorker(ctx, id, directory, events)
		if err != nil {
			return err
		}
		workers = append(workers, worker)
	}
	metadata := result{
		GoVersion: runtime.Version(), OS: runtime.GOOS, Architecture: runtime.GOARCH,
		CPUs: runtime.NumCPU(), Rounds: rounds, AccountsPerGroup: group,
		Accounts: 4 * group, Transactions: 4 * group * rounds,
		PollMilliseconds: observationInterval.Milliseconds(),
		Observations:     make([][4]float64, rounds), LogBytes: make(map[string]int64),
		Measurement: "Each process times from the startup barrier to observation of its persisted root progress output. Includes QUIC connection establishment, verification, four-Bracha ordering, bank execution and ordinary fsync persistence. Excludes workload signing, process creation and credential setup. Final account verification may overlap the final progress observation; shutdown is afterwards. Polling resolution is nominal, not a bound on observation delay.",
	}
	for _, batches := range workload.Batches {
		for _, batch := range batches {
			var proposal []tob.Transaction
			for _, payment := range batch {
				proposal = append(proposal, tob.Payment(payment))
			}
			encoded, err := json.Marshal(tob.Proposal{Transactions: proposal, Stamp: time.Now().UTC()})
			if err != nil {
				return err
			}
			metadata.MaxProposalBytes = max(metadata.MaxProposalBytes, len(encoded))
			metadata.MaxBrachaBodyBytes = max(metadata.MaxBrachaBodyBytes, len(encoded))
		}
	}
	hello := make(map[dissy.ID]report)
	for len(hello) < 4 {
		message, err := nextReport(ctx, events)
		if err != nil {
			return err
		}
		if message.Kind != "hello" || hello[message.Party].Kind != "" {
			return fmt.Errorf("unexpected initialization report: %+v", message)
		}
		hello[message.Party] = message
	}
	for i, worker := range workers {
		identity := hello[worker.id]
		public, err := x509.ParsePKIXPublicKey(identity.PublicKey)
		if err != nil {
			return err
		}
		key, ok := public.(*ecdsa.PublicKey)
		if !ok {
			return fmt.Errorf("%s supplied a non-ECDSA key", worker.id)
		}
		certificate, err := ca.Issue(string(worker.id), key)
		if err != nil {
			return err
		}
		peers := make(map[dissy.ID]dissy.PeerConfig)
		for j := range 4 {
			if i != j {
				peers[dissy.ID(fmt.Sprintf("P%d", j+1))] = dissy.PeerConfig{Address: addresses[j]}
			}
		}
		if err := worker.send.Encode(setup{
			Kind: "setup", Directory: filepath.Join(directory, string(worker.id)),
			Address: addresses[i], Peers: peers, Certificate: certificate.Raw, CA: ca.Certificate.Raw,
			Accounts: workload.Accounts, Batches: workload.Batches[i],
		}); err != nil {
			return err
		}
		identity.PublicKey = nil
		metadata.Workers = append(metadata.Workers, identity)
	}
	ready := make(map[dissy.ID]bool)
	for len(ready) < 4 {
		message, err := nextReport(ctx, events)
		if err != nil {
			return err
		}
		if message.Kind != "ready" || ready[message.Party] {
			return fmt.Errorf("unexpected readiness report: %+v", message)
		}
		ready[message.Party] = true
	}
	metadata.StartedAt = time.Now()
	fmt.Printf("Four QUIC processes ready; largest encoded Bracha body: %d bytes.\n", metadata.MaxBrachaBodyBytes)
	fmt.Printf(" Height       P1 s       P2 s       P3 s       P4 s     Mean s    +%d s\n", 4*group)
	for _, worker := range workers {
		if err := worker.send.Encode(command{Kind: "start"}); err != nil {
			return err
		}
	}
	complete := make(map[dissy.ID]bool)
	counts := [4]int{}
	printed, previousMean := 0, 0.0
	for len(complete) < 4 {
		message, err := nextReport(ctx, events)
		if err != nil {
			return err
		}
		index := -1
		for i, worker := range workers {
			if worker.id == message.Party {
				index = i
			}
		}
		if index < 0 {
			return fmt.Errorf("unknown worker %s", message.Party)
		}
		switch message.Kind {
		case "progress":
			if message.Round != counts[index]+1 || message.Round > rounds || message.Height != uint64(4*group*message.Round) || message.Seconds <= 0 {
				return fmt.Errorf("unexpected progress: %+v", message)
			}
			counts[index]++
			metadata.Observations[message.Round-1][index] = message.Seconds
		case "complete":
			if counts[index] != rounds || complete[message.Party] {
				return fmt.Errorf("unexpected completion: %+v", message)
			}
			complete[message.Party] = true
		default:
			return fmt.Errorf("unexpected worker report: %+v", message)
		}
		for printed < rounds && min(counts[0], counts[1], counts[2], counts[3]) > printed {
			times := metadata.Observations[printed]
			mean := (times[0] + times[1] + times[2] + times[3]) / 4
			fmt.Printf("%7d %10.3f %10.3f %10.3f %10.3f %10.3f %9.3f\n", 4*group*(printed+1), times[0], times[1], times[2], times[3], mean, mean-previousMean)
			printed++
			previousMean = mean
		}
	}
	// A fast replica must continue serving slow peers until all four finish.
	for _, worker := range workers {
		if err := worker.send.Encode(command{Kind: "stop"}); err != nil {
			return err
		}
	}
	for _, worker := range workers {
		workerErr := <-worker.exit
		worker.exit <- workerErr // Preserve it for the unconditional cleanup.
		if workerErr != nil {
			return workerErr
		}
		var size int64
		err := filepath.WalkDir(filepath.Join(directory, string(worker.id), "persist"), func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if !entry.IsDir() {
				info, err := entry.Info()
				if err != nil {
					return err
				}
				size += info.Size()
			}
			return nil
		})
		if err != nil {
			return err
		}
		metadata.LogBytes[string(worker.id)] = size
	}
	if err := writeResults(directory, metadata); err != nil {
		return err
	}
	fmt.Printf("Verified ordered height %d and every balance = 100 on all four replicas.\n", metadata.Transactions)
	fmt.Printf("Saved %s and results.json.\n", filepath.Join(directory, "results.csv"))
	return nil
}

// nextReport waits for a worker's next report or for the benchmark context to
// end.
func nextReport(ctx context.Context, events <-chan workerEvent) (report, error) {
	select {
	case <-ctx.Done():
		return report{}, ctx.Err()
	case event := <-events:
		return event.report, event.err
	}
}

// launchWorker starts a replica process and connects its input and output to
// the coordinator's control channel.
func launchWorker(ctx context.Context, id dissy.ID, directory string, events chan<- workerEvent) (*workerProcess, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	command := exec.CommandContext(ctx, executable, "-worker", string(id))
	input, err := command.StdinPipe()
	if err != nil {
		return nil, err
	}
	output, err := command.StdoutPipe()
	if err != nil {
		_ = input.Close()
		return nil, err
	}
	log, err := os.Create(filepath.Join(directory, string(id)+".log"))
	if err != nil {
		_ = input.Close()
		_ = output.Close()
		return nil, err
	}
	command.Stderr = log
	if err := command.Start(); err != nil {
		_ = input.Close()
		_ = output.Close()
		_ = log.Close()
		return nil, err
	}
	worker := &workerProcess{id: id, input: input, send: json.NewEncoder(input), exit: make(chan error, 1)}
	go func() {
		decoder := json.NewDecoder(output)
		var decodeErr error
		for {
			var message report
			if decodeErr = decoder.Decode(&message); decodeErr != nil {
				break
			}
			if message.Party != id {
				decodeErr = fmt.Errorf("worker %s claimed %s", id, message.Party)
				break
			}
			select {
			case events <- workerEvent{report: message}:
			case <-ctx.Done():
			}
		}
		if errors.Is(decodeErr, io.EOF) {
			decodeErr = nil
		} else if decodeErr != nil {
			// Invalid output must fail the run even if the worker is now waiting
			// for a command. Otherwise Wait and the coordinator could deadlock.
			_ = command.Process.Kill()
		}
		waitErr := errors.Join(decodeErr, command.Wait(), log.Close())
		worker.exit <- waitErr
		select {
		case events <- workerEvent{err: fmt.Errorf("%s exited; inspect %s: %v", id, log.Name(), waitErr)}:
		case <-ctx.Done():
		}
	}()
	return worker, nil
}

// Reserve four distinct ephemeral ports during setup. Public NewQUICTransport
// owns its socket, so release these before workers bind; a collision fails setup.
func localAddresses() ([4]string, error) {
	var addresses [4]string
	var sockets []net.PacketConn
	defer func() {
		for _, socket := range sockets {
			_ = socket.Close()
		}
	}()
	for i := range addresses {
		socket, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			return addresses, err
		}
		sockets = append(sockets, socket)
		addresses[i] = socket.LocalAddr().String()
	}
	return addresses, nil
}

// writeResults saves the completed measurements in the run directory.
func writeResults(directory string, result result) error {
	encoded, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(directory, "results.json"), append(encoded, '\n'), 0600); err != nil {
		return err
	}
	file, err := os.Create(filepath.Join(directory, "results.csv"))
	if err != nil {
		return err
	}
	writer := csv.NewWriter(file)
	_ = writer.Write([]string{"height", "P1_seconds", "P2_seconds", "P3_seconds", "P4_seconds", "mean_seconds", "interval_seconds"})
	previous := 0.0
	for i, times := range result.Observations {
		mean := (times[0] + times[1] + times[2] + times[3]) / 4
		row := []string{strconv.Itoa(4 * result.AccountsPerGroup * (i + 1))}
		for _, value := range append(times[:], mean, mean-previous) {
			row = append(row, strconv.FormatFloat(value, 'f', 6, 64))
		}
		_ = writer.Write(row)
		previous = mean
	}
	writer.Flush()
	return errors.Join(writer.Error(), file.Close())
}
