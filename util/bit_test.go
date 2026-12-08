package util_test

import (
	"encoding/json"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

func TestBitUsesNumericJSON(t *testing.T) {
	for _, bit := range []util.Bit{0, 1} {
		body, err := json.Marshal(bit)
		if err != nil || string(body) != string([]byte{'0' + byte(bit)}) {
			t.Fatalf("marshal %d: %s, %v", bit, body, err)
		}
		if got := dissy.Unmar[util.Bit](append(append([]byte(" \n"), body...), ' ')); got != bit {
			t.Fatalf("round-trip %d: got %d", bit, got)
		}
	}
	if _, err := json.Marshal(util.Bit(2)); err == nil {
		t.Fatal("invalid locally constructed bit was marshalled")
	}
}

func TestBitRejectsNonBitsAndExplicitlyDefaultsToZero(t *testing.T) {
	for _, text := range []string{"2", "-1", "255", "256", "1.0", "1e0", "true", "false", `"1"`, "null", "{}", "[]"} {
		t.Run(text, func(t *testing.T) {
			body := dissy.Body(text)
			if value, ok := dissy.UnmarQ[util.Bit](body); ok || value != 0 {
				t.Fatalf("non-bit decoded as %d, %v", value, ok)
			}
			if value := dissy.UnmarZ[util.Bit](body); value != 0 {
				t.Fatalf("non-bit defaulted to %d", value)
			}
			defer func() {
				if recover() == nil {
					t.Error("strict decoding accepted a non-bit")
				}
			}()
			_ = dissy.Unmar[util.Bit](body)
		})
	}
}
