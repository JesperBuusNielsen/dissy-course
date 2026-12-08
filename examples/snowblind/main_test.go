package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/JesperBuusNielsen/dissy-course/snowblind"
)

func TestPublishedExampleSignature(t *testing.T) {
	var output bytes.Buffer
	if err := run(&output); err != nil {
		t.Fatal(err)
	}
	var result struct {
		Suite     string
		PublicKey snowblind.PublicKey
		Message   string
		Signature snowblind.Signature
	}
	if err := json.NewDecoder(&output).Decode(&result); err != nil {
		t.Fatal(err)
	}
	if result.Suite != snowblind.Suite || !snowblind.Verify(result.PublicKey, []byte(result.Message), result.Signature) {
		t.Fatal("the exported example does not verify independently")
	}
}
