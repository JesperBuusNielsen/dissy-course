package main

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestCoordinatorPipeGracefullyStopsChild(t *testing.T) {
	if os.Getenv("DISSY_TEST_COORDINATOR_CHILD") == "1" {
		ctx, cancel := coordinatorContext(context.Background(), os.Stdin)
		defer cancel()
		if _, err := os.Stdout.WriteString("ready\n"); err != nil {
			t.Fatal(err)
		}
		<-ctx.Done()
		// This stands for orderly worker cleanup, such as its deferred snapshot.
		if err := os.WriteFile(os.Getenv("DISSY_TEST_COORDINATOR_MARKER"), []byte("stopped"), 0600); err != nil {
			t.Fatal(err)
		}
		return
	}

	marker := filepath.Join(t.TempDir(), "stopped")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCoordinatorPipeGracefullyStopsChild$")
	cmd.Env = append(os.Environ(), "DISSY_TEST_COORDINATOR_CHILD=1", "DISSY_TEST_COORDINATOR_MARKER="+marker)
	cmd.Stderr = os.Stderr
	stop, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		stop.Close()
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		stop.Close()
		output.Close()
		t.Fatal(err)
	}
	child := &childProcess{cmd: cmd, stop: stop, done: make(chan struct{})}
	result := make(chan error, 1)
	go func() {
		result <- cmd.Wait()
		close(child.done)
	}()
	t.Cleanup(func() {
		stop.Close()
		_ = cmd.Process.Kill()
		<-child.done
	})
	if line, err := bufio.NewReader(output).ReadString('\n'); err != nil || line != "ready\n" {
		t.Fatalf("child readiness: %q, %v", line, err)
	}
	stopChildren([]*childProcess{child})
	if err := <-result; err != nil {
		t.Fatalf("child did not stop gracefully: %v", err)
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != "stopped" {
		t.Fatalf("child cleanup did not run: %q, %v", data, err)
	}
}
