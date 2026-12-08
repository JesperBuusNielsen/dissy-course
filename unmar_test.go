package dissy_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

func TestUnmarValuesAndZeroPolicy(t *testing.T) {
	for _, test := range []struct {
		body string
		want bool
		ok   bool
	}{
		{`true`, true, true},
		{`false`, false, true},
		{`null`, false, true}, // Keep encoding/json's existing null semantics.
		{`{"decision":true}`, false, false},
		{`"false"`, false, false},
		{`broken JSON`, false, false},
	} {
		t.Run(test.body, func(t *testing.T) {
			body := dissy.Body(test.body)
			got, ok := dissy.UnmarQ[bool](body)
			if got != test.want || ok != test.ok {
				t.Fatalf("UnmarQ = (%v, %v), want (%v, %v)", got, ok, test.want, test.ok)
			}
			if got := dissy.UnmarZ[bool](body); got != test.want {
				t.Fatalf("UnmarZ = %v, want %v", got, test.want)
			}
			if test.ok && dissy.Unmar[bool](body) != test.want {
				t.Fatal("Unmar disagrees with successful UnmarQ")
			}
		})
	}
	defer func() {
		failure, ok := recover().(dissy.Violation)
		if !ok || !strings.HasPrefix(failure.Message, "decode stored body as bool:") {
			t.Fatalf("Unmar panic = %#v, want decoding Violation", failure)
		}
	}()
	dissy.Unmar[bool](dissy.Body(`{"decision":true}`))
}

func TestUnmarErrorDiscardsPartialStructAndMap(t *testing.T) {
	type record struct {
		Label string
		Count int
	}
	body := dissy.Body(`{"Label":"already set","Count":"wrong type"}`)
	if got, ok := dissy.UnmarQ[record](body); got != (record{}) || ok {
		t.Fatalf("partial struct escaped UnmarQ: (%#v, %v)", got, ok)
	}
	if got := dissy.UnmarZ[record](body); got != (record{}) {
		t.Fatalf("partial struct escaped UnmarZ: %#v", got)
	}
	body = dissy.Body(`{"good":1,"bad":"wrong type"}`)
	if got, ok := dissy.UnmarQ[map[string]int](body); got != nil || ok {
		t.Fatalf("partial map escaped UnmarQ: (%#v, %v)", got, ok)
	}
	if got := dissy.UnmarZ[map[string]int](body); got != nil {
		t.Fatalf("partial map escaped UnmarZ: %#v", got)
	}
	// The helpers do not impose schema validation beyond encoding/json.
	if got, ok := dissy.UnmarQ[record](dissy.Body(`{"unknown":7}`)); got != (record{}) || !ok {
		t.Fatalf("unknown/missing fields changed decoding policy: (%#v, %v)", got, ok)
	}
}

func TestUnmarBodyIsNormalizedDetachedAndIdempotent(t *testing.T) {
	source := dissy.Body(` { "label": "<tag>", "values": [ 1, 2 ] } `)
	want := []byte(`{"label":"\u003ctag\u003e","values":[1,2]}`)
	for name, decode := range map[string]func(dissy.Body) dissy.Body{
		"strict": dissy.Unmar[dissy.Body],
		"query": func(body dissy.Body) dissy.Body {
			value, ok := dissy.UnmarQ[dissy.Body](body)
			if !ok {
				t.Fatal("valid opaque body failed to decode")
			}
			return value
		},
		"zero": dissy.UnmarZ[dissy.Body],
	} {
		t.Run(name, func(t *testing.T) {
			input := append(dissy.Body(nil), source...)
			got := decode(input)
			if !bytes.Equal(got, want) {
				t.Fatalf("body = %s, want %s", got, want)
			}
			input[1] = 'X'
			if !bytes.Equal(got, want) {
				t.Fatal("decoded body shares storage with input")
			}
			again := decode(got)
			if !bytes.Equal(again, got) {
				t.Fatal("normalization is not idempotent")
			}
			got[0] = 'X'
			if !bytes.Equal(again, want) {
				t.Fatal("already-normalized body was not detached")
			}
		})
	}
}

func TestUnmarBodyRejectsInvalidJSON(t *testing.T) {
	body := dissy.Body(`{`)
	if got, ok := dissy.UnmarQ[dissy.Body](body); got != nil || ok {
		t.Fatalf("invalid opaque body = (%s, %v)", got, ok)
	}
	if got := dissy.UnmarZ[dissy.Body](body); got != nil {
		t.Fatalf("invalid opaque body default = %s, want nil", got)
	}
	defer func() {
		failure, ok := recover().(dissy.Violation)
		if !ok || failure.Message != "normalize stored JSON body: invalid JSON body" {
			t.Fatalf("Unmar panic = %#v, want normalization Violation", failure)
		}
	}()
	dissy.Unmar[dissy.Body](body)
}

type unmarErrorRecord struct {
	Value string
}

func (record *unmarErrorRecord) UnmarshalJSON([]byte) error {
	record.Value = "partial result"
	return errors.New("custom decoder rejected body")
}

type unmarPanicRecord struct{}

var unmarPanic = errors.New("custom decoder programming failure")

func (*unmarPanicRecord) UnmarshalJSON([]byte) error {
	panic(unmarPanic)
}

func TestUnmarCustomDecoderErrorVersusPanic(t *testing.T) {
	body := dissy.Body(`{}`)
	if got, ok := dissy.UnmarQ[unmarErrorRecord](body); got != (unmarErrorRecord{}) || ok {
		t.Fatalf("custom error = (%#v, %v), want fresh zero and false", got, ok)
	}
	if got := dissy.UnmarZ[unmarErrorRecord](body); got != (unmarErrorRecord{}) {
		t.Fatalf("custom error default = %#v, want fresh zero", got)
	}
	for name, decode := range map[string]func(){
		"strict": func() { dissy.Unmar[unmarPanicRecord](body) },
		"query":  func() { dissy.UnmarQ[unmarPanicRecord](body) },
		"zero":   func() { dissy.UnmarZ[unmarPanicRecord](body) },
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if failure := recover(); failure != unmarPanic {
					t.Fatalf("panic = %#v, want original programming panic", failure)
				}
			}()
			decode()
		})
	}
}
