//go:build unix || windows

package main

import "testing"

func TestWorkerLockExcludesDuplicateWriterAndReleases(t *testing.T) {
	directory := t.TempDir()
	unlock, err := lockWorker(directory)
	if err != nil {
		t.Fatal(err)
	}
	if duplicate, err := lockWorker(directory); err == nil {
		duplicate()
		unlock()
		t.Fatal("two workers can write the same persistence directory")
	}
	unlock()
	unlock, err = lockWorker(directory)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
}
