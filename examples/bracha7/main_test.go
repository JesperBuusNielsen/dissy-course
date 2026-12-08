package main

import (
	"bytes"
	"testing"
)

func TestBracha7Run(t *testing.T) {
	var output bytes.Buffer
	if err := run(&output); err != nil {
		t.Fatal(err)
	}
	if got, want := output.String(), "All 7 parties received the same broadcast: hello.\n"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}
