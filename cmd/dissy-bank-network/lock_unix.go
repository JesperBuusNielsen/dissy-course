//go:build unix

package main

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// lockWorker acquires the OS lock on this Party’s state directory. The caller holds it
// until shutdown so only one worker can write the history.
func lockWorker(directory string) (func(), error) {
	file, err := os.OpenFile(filepath.Join(directory, "worker.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		file.Close()
		return nil, fmt.Errorf("another process may already own %s: %w", directory, err)
	}
	return func() { _ = file.Close() }, nil
}
