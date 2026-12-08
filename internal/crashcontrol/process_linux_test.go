//go:build linux

package crashcontrol

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProcStatWithParenthesesInName(t *testing.T) {
	state, start, err := parseProcessStat("123 (worker (x)) T " + strings.Repeat("0 ", 18) + "456 0 0")
	if err != nil || state != "T" || start != "456" {
		t.Fatalf("%s %s %v", state, start, err)
	}
	if start, err := CurrentProcessStartTicks(); err != nil || start == "" {
		t.Fatalf("self: %s %v", start, err)
	}
}

func TestTelemetryReaderDoesNotFollowSymlinks(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	link := filepath.Join(dir, "status.json")
	if err := os.WriteFile(target, []byte(`{"height":3}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := readTelemetry(link); err == nil {
		t.Fatal("followed telemetry symlink")
	}
	if _, err := readTelemetry(target); err != nil {
		t.Fatal(err)
	}
}
