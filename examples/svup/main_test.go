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
	for i := 1; i <= 4; i++ {
		zero := fmt.Sprintf("P%d updated: 0\n", i)
		one := fmt.Sprintf("P%d updated: 1\n", i)
		if !strings.Contains(output.String(), zero) && !strings.Contains(output.String(), one) {
			t.Fatalf("P%d did not report a numeric bit update: %s", i, output.String())
		}
	}
	if strings.Contains(output.String(), "decided:") {
		t.Fatalf("a 2–2 original vote split cannot decide in one phase: %s", output.String())
	}
}
