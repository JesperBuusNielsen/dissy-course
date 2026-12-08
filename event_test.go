package dissy_test

import (
	"encoding/json"
	"reflect"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

func TestCrossSessionEventJSONRoundTrip(t *testing.T) {
	parent := dissy.Endpoint{SID: dissy.MustSID("/base"), Party: dissy.MustID("party1")}
	child := parent.Child(dissy.MustID("echo"))
	want := dissy.Event{
		Kind: dissy.EventInput,
		From: parent,
		To:   child,
		MID:  dissy.MustID("request"),
		Body: json.RawMessage(`"hello"`),
	}

	encoded, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var got dissy.Event
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("JSON round trip produced %+v, want %+v; JSON: %s", got, want, encoded)
	}
}

func TestActivateEventJSONOmitsEmptyEndpoints(t *testing.T) {
	encoded, err := json.Marshal(dissy.Event{Kind: dissy.EventActivate})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(encoded), `{"kind":"activate"}`; got != want {
		t.Fatalf("activate JSON = %s, want %s", got, want)
	}
}

func TestChoiceEventJSONRoundTrip(t *testing.T) {
	endpoint := dissy.Endpoint{SID: dissy.MustSID("/base"), Party: dissy.MustID("party1")}
	want := dissy.Event{
		Kind: dissy.EventChoice,
		From: endpoint,
		To:   endpoint,
		CID:  dissy.MustID("coin"),
		Body: json.RawMessage(`{"round":7,"value":1}`),
	}

	encoded, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var got dissy.Event
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Choice JSON round trip produced %+v, want %+v; JSON: %s", got, want, encoded)
	}
}
