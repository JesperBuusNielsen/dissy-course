package main

import (
	"bytes"
	"encoding/json"
	"io"
	"testing"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

type checkpointBetweenReads struct {
	published bool
	consumed  bool
}

func (outputs *checkpointBetweenReads) Get(mid dissy.ID) (dissy.Body, bool) {
	if mid == "verified" && outputs.published {
		return dissy.Body(`true`), true
	}
	return nil, false
}

func (outputs *checkpointBetweenReads) Next(mid dissy.ID) (dissy.Body, bool) {
	if mid != "progress" || outputs.consumed {
		return nil, false
	}
	if !outputs.published {
		// This read observed the old horizon. Publication happens before the
		// driver can make its next read, exposing progress and verification.
		outputs.published = true
		return nil, false
	}
	outputs.consumed = true
	return dissy.Body(`{"round":1,"height":8}`), true
}

func TestWorkerReportsProgressBeforeCompletionAcrossCheckpointPublication(t *testing.T) {
	outputs := &checkpointBetweenReads{}
	var wire bytes.Buffer
	encoder := json.NewEncoder(&wire)
	begin := time.Now().Add(-time.Second)
	complete, err := reportWorkerProgress(outputs, encoder, "P1", begin, false)
	if err != nil || complete || wire.Len() != 0 {
		t.Fatalf("first poll bypassed pending progress: complete=%v, err=%v, reports=%s", complete, err, &wire)
	}
	complete, err = reportWorkerProgress(outputs, encoder, "P1", begin, complete)
	if err != nil || !complete {
		t.Fatalf("second poll did not complete: complete=%v, err=%v", complete, err)
	}
	decoder := json.NewDecoder(&wire)
	var progress, completion report
	if err := decoder.Decode(&progress); err != nil {
		t.Fatal(err)
	}
	if progress.Kind != "progress" || progress.Party != "P1" || progress.Round != 1 || progress.Height != 8 || progress.Seconds <= 0 {
		t.Fatalf("first report = %+v", progress)
	}
	if err := decoder.Decode(&completion); err != nil {
		t.Fatal(err)
	}
	if completion.Kind != "complete" || completion.Party != "P1" {
		t.Fatalf("second report = %+v", completion)
	}
	if err := decoder.Decode(&report{}); err != io.EOF {
		t.Fatalf("extra reports: %v", err)
	}
	// Completed replicas keep serving peers; later polls must not report twice.
	complete, err = reportWorkerProgress(outputs, encoder, "P1", begin, complete)
	if err != nil || !complete || wire.Len() != 0 {
		t.Fatalf("completed poll repeated output: complete=%v, err=%v, reports=%s", complete, err, &wire)
	}
}
