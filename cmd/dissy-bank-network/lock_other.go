//go:build !unix && !windows

package main

import "fmt"

// lockWorker reports that this platform lacks an implementation of the worker’s
// single-writer lock.
func lockWorker(directory string) (func(), error) {
	return nil, fmt.Errorf("the local multi-process runner requires Unix or Windows file locking")
}
