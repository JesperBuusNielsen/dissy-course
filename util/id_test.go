package util_test

import (
	"math"
	"testing"

	"github.com/JesperBuusNielsen/dissy-course/util"
)

type sequence uint64

func TestToIDPreservesIntegerValue(t *testing.T) {
	if got := util.ToID(0); got != "0" {
		t.Fatalf("zero = %q", got)
	}
	if got := util.ToID(sequence(42)); got != "42" {
		t.Fatalf("named integer = %q", got)
	}
	if got := util.ToID(uint64(math.MaxUint64)); got != "18446744073709551615" {
		t.Fatalf("maximum integer lost precision: %q", got)
	}
	defer func() {
		if _, ok := recover().(error); !ok {
			t.Fatal("negative integer did not panic with an error")
		}
	}()
	util.ToID(-1)
}
