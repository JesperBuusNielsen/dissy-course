package main

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// lockWorker acquires a Windows file lock for the lifetime of the worker to prevent two
// processes writing the same Party history.
func lockWorker(directory string) (func(), error) {
	file, err := os.OpenFile(filepath.Join(directory, "worker.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	// A byte-range lock also works on an empty file. Closing this handle releases
	// the lock, including after a process crash; no stale lock-file deletion.
	var overlapped windows.Overlapped
	flags := uint32(windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY)
	if err := windows.LockFileEx(windows.Handle(file.Fd()), flags, 0, 1, 0, &overlapped); err != nil {
		file.Close()
		return nil, fmt.Errorf("another process may already own %s: %w", directory, err)
	}
	return func() { _ = file.Close() }, nil
}
