package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	var output bytes.Buffer
	if err := run(&output); err != nil {
		t.Fatal(err)
	}
	if strings.Count(output.String(), "A has 50 at height 4; historical reads agree.") != 4 {
		t.Fatalf("missing replica reports: %s", &output)
	}
}

func TestRunThreeBracha(t *testing.T) {
	var output bytes.Buffer
	if err := runWithTOB(&output, "three"); err != nil {
		t.Fatal(err)
	}
	if strings.Count(output.String(), "A has 50 at height 4; historical reads agree.") != 4 {
		t.Fatalf("missing replica reports: %s", &output)
	}
}

func TestUnknownTOB(t *testing.T) {
	var output bytes.Buffer
	if err := runWithTOB(&output, "unknown"); err == nil {
		t.Fatal("unknown TOB was accepted")
	}
}
