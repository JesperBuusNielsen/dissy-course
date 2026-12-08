package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestSVUP7Run(t *testing.T) {
	var output bytes.Buffer
	if err := run(&output); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 8 {
		t.Fatalf("expected seven updates and an explanation, got:\n%s", output.String())
	}
	for i := 1; i <= 7; i++ {
		zero := fmt.Sprintf("P%d updated: 0", i)
		one := fmt.Sprintf("P%d updated: 1", i)
		if lines[i-1] != zero && lines[i-1] != one {
			t.Fatalf("P%d did not report a numeric bit update: %s", i, lines[i-1])
		}
	}
}
