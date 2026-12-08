//go:build linux || darwin

package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
)

func TestWorkerStatusGroupReadableWithRestrictiveUmask(t *testing.T) {
	const helperPath = "DISSY_TEST_STATUS_UMASK_PATH"
	if filename := os.Getenv(helperPath); filename != "" {
		// Isolate the process-global umask from other tests and their goroutines.
		syscall.Umask(0077)
		height := uint64(42)
		if err := writeWorkerStatus(filename, workerStatus{PID: os.Getpid(), Height: &height}); err != nil {
			t.Fatal(err)
		}
		return
	}
	for _, leftover := range []bool{false, true} {
		name := "new"
		if leftover {
			name = "leftover-private-temporary"
		}
		t.Run(name, func(t *testing.T) {
			filename := filepath.Join(t.TempDir(), "status.json")
			if leftover {
				if err := os.WriteFile(filename+".new", []byte("old incomplete observation"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			command := exec.Command(os.Args[0], "-test.run=^TestWorkerStatusGroupReadableWithRestrictiveUmask$")
			command.Env = append(os.Environ(), helperPath+"="+filename)
			if output, err := command.CombinedOutput(); err != nil {
				t.Fatalf("status helper: %v\n%s", err, output)
			}
			info, err := os.Stat(filename)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0640 {
				t.Fatalf("status permissions %04o: supervisor group needs read access; others must have none", info.Mode().Perm())
			}
			data, err := os.ReadFile(filename)
			if err != nil {
				t.Fatal(err)
			}
			var status workerStatus
			if err := json.Unmarshal(data, &status); err != nil || status.Height == nil || *status.Height != 42 {
				t.Fatalf("incomplete observation: %s (%v)", data, err)
			}
		})
	}
}
