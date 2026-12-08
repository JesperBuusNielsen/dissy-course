package main

import (
	"bytes"
	"testing"
)

func TestScriptedRun(t *testing.T) {
	var output bytes.Buffer
	if err := run(&output); err != nil {
		t.Fatal(err)
	}
	want := "" +
		"deliver /base/session1:message,party1->party2\n" +
		"deliver /base/session2:message,party1->party2\n" +
		"deliver /base/session2:reply,party2->party1\n" +
		"deliver /base/session1:reply,party2->party1\n" +
		"party1 /base/session1 result: ack red\n" +
		"party1 /base/session2 result: ack blue\n" +
		"party2 /base/session1 result: red\n" +
		"party2 /base/session2 result: blue\n"
	if got := output.String(); got != want {
		t.Fatalf("output:\n%s\nwant:\n%s", got, want)
	}
}
