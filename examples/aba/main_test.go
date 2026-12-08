package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	var output bytes.Buffer
	if err := run(&output); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("output = %q, want four decisions", output.String())
	}
	decision := strings.TrimPrefix(lines[0], "P1 decided: ")
	if decision != "0" && decision != "1" {
		t.Fatalf("invalid decision: %q", lines[0])
	}
	for i, line := range lines {
		if want := fmt.Sprintf("P%d decided: %s", i+1, decision); line != want {
			t.Fatalf("line = %q, want %q", line, want)
		}
	}
}
