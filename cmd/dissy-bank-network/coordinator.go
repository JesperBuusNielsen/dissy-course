package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

// childProcess is the coordinator’s handle to one OS worker. Each worker owns a DISSY
// Party. Closing its control pipe requests an orderly shutdown.
type childProcess struct {
	// Party ID expected in the readiness report from this process.
	party dissy.ID
	cmd   *exec.Cmd
	// Write end of the pipe connected to the worker’s stdin. Closing it signals
	// shutdown.
	stop io.WriteCloser
	// Closed once the coordinator has reaped this process.
	done chan struct{}
}

// childExit tells the coordinator which local process exited and how its OS command
// finished.
type childExit struct {
	party dissy.ID
	err   error
}

// runNetwork starts the configured workers and waits for startup reports. It supervises
// their process lifetimes while the workers themselves run the distributed protocols.
func runNetwork(ctx context.Context, directory, httpAddress string, udpBase int) error {
	warnTeachingKeys(os.Stdout)
	directory, network, err := prepareNetwork(directory, httpAddress, udpBase)
	if err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	fmt.Printf("DISSY bank state and configuration: %s\n", directory)
	fmt.Println("Four bank processes and Reader1 use separate durable logs and authenticated QUIC connections.")
	fmt.Println("Development certificates last 24 hours; restarting reuses the saved credentials and ledger.")
	ready := make(chan readyReport, len(network.Workers))
	exited := make(chan childExit, len(network.Workers))
	var children []*childProcess
	defer func() { stopChildren(children) }()
	for _, filename := range network.Workers {
		if ctx.Err() != nil {
			return nil
		}
		filename = filepath.Join(directory, filename)
		config, err := readWorker(filename)
		if err != nil {
			return err
		}
		child, err := startChild(executable, filename, config.Party, ready, exited)
		if err != nil {
			return err
		}
		children = append(children, child)
	}
	seen := make(map[dissy.ID]bool)
	walletAddress := ""
	for {
		select {
		case <-ctx.Done():
			return nil
		case report := <-ready:
			if seen[report.Party] {
				return fmt.Errorf("duplicate ready report from %s", report.Party)
			}
			seen[report.Party] = true
			if report.HTTPAddress != "" {
				walletAddress = report.HTTPAddress
			}
			if len(seen) == len(children) {
				fmt.Printf("Wallet and registered reader: http://%s\n", walletAddress)
				fmt.Println("Network CSAUMAIN. Ctrl-C stops the processes; use the same -dir to restore them.")
			}
		case exit := <-exited:
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("%s stopped (%v); see %s", exit.party, exit.err, filepath.Join(directory, string(exit.party), "process.log"))
		}
	}
}

// startChild launches one worker with its own config and relays its readiness and exit
// to the coordinator.
func startChild(executable, config string, party dissy.ID, ready chan<- readyReport, exited chan<- childExit) (*childProcess, error) {
	logfile, err := os.OpenFile(filepath.Join(filepath.Dir(config), "process.log"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(executable, "-config", config, "-parent-pipe")
	stop, err := cmd.StdinPipe()
	if err != nil {
		logfile.Close()
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		stop.Close()
		logfile.Close()
		return nil, err
	}
	cmd.Stderr = logfile
	if err := cmd.Start(); err != nil {
		stop.Close()
		output.Close()
		logfile.Close()
		return nil, err
	}
	child := &childProcess{party: party, cmd: cmd, stop: stop, done: make(chan struct{})}
	go func() {
		// Stdout is just a readiness report; all protocol traffic uses QUIC.
		scanner := bufio.NewScanner(io.TeeReader(output, logfile))
		for scanner.Scan() {
			var report readyReport
			if json.Unmarshal(scanner.Bytes(), &report) == nil && report.Kind == "ready" && report.Party == party {
				ready <- report
			}
		}
		err := errors.Join(scanner.Err(), cmd.Wait(), logfile.Close())
		close(child.done)
		exited <- childExit{party: party, err: err}
	}()
	return child, nil
}

// stopChildren closes each worker’s control pipe and waits for the processes to finish,
// escalating to termination if needed.
func stopChildren(children []*childProcess) {
	for _, child := range children {
		// The coordinator owns this pipe. EOF requests an orderly local stop on
		// every OS, and also arrives if the coordinator itself exits abruptly.
		_ = child.stop.Close()
	}
	// This bounds an explicit developer-requested process shutdown, not a
	// protocol wait, retry, or conclusion about a remote party's failure.
	deadline := time.NewTimer(8 * time.Second)
	defer deadline.Stop()
	for _, child := range children {
		select {
		case <-child.done:
		case <-deadline.C:
			for _, remaining := range children {
				_ = remaining.cmd.Process.Kill()
			}
			for _, remaining := range children {
				<-remaining.done
			}
			return
		}
	}
}
