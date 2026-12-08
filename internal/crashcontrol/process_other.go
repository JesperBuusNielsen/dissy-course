//go:build !linux

package crashcontrol

import "errors"

func processInfo(int) (string, string, error) {
	return "", "", errors.New("crash supervision requires Linux")
}

// CurrentProcessStartTicks reports that process identification for the crash-board
// requires Linux.
func CurrentProcessStartTicks() (string, error) {
	return "", errors.New("crash supervision requires Linux")
}

func readTelemetry(string) ([]byte, error) {
	return nil, errors.New("crash supervision requires Linux")
}
