package main

import (
	"bytes"
	"testing"
)

func TestWindowedFIFORun(t *testing.T) {
	var output bytes.Buffer
	if err := run(&output); err != nil {
		t.Fatal(err)
	}
	if got, want := output.String(), "P2 received all 100 messages in order.\n"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}
