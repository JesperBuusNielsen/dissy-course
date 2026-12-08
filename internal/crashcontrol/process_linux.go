//go:build linux

package crashcontrol

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// processInfo identifies the running Linux process behind the service PID. The agent
// uses its state to distinguish a paused worker and its start time to match telemetry.
func processInfo(pid int) (state, start string, err error) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return "", "", err
	}
	return parseProcessStat(string(data))
}

func parseProcessStat(data string) (state, start string, err error) {
	// The comm field may contain spaces and parentheses. Fields after the last
	// closing parenthesis start at field 3 (state); field 22 is starttime.
	end := strings.LastIndex(data, ") ")
	if end < 0 {
		return "", "", fmt.Errorf("invalid process stat")
	}
	fields := strings.Fields(data[end+2:])
	if len(fields) < 20 {
		return "", "", fmt.Errorf("short process stat")
	}
	if _, err := strconv.ParseUint(fields[19], 10, 64); err != nil {
		return "", "", err
	}
	return fields[0], fields[19], nil
}

// CurrentProcessStartTicks distinguishes reused PIDs in worker telemetry. It
// is an OS process identity, never a protocol timestamp or ledger-time source.
func CurrentProcessStartTicks() (string, error) {
	_, start, err := processInfo(os.Getpid())
	return start, err
}

// readTelemetry reads the worker’s observation from the configured regular file. This
// crosses from the worker process into the privileged control agent.
func readTelemetry(path string) ([]byte, error) {
	// The worker may replace its observation, but may not make this privileged
	// process follow a symlink into unrelated files or block on a special file.
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 16<<10 {
		return nil, fmt.Errorf("invalid telemetry file")
	}
	return io.ReadAll(io.LimitReader(file, 16<<10))
}
