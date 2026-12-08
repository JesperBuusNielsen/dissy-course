package util

import (
	"fmt"
	"strconv"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

// ToID converts a non-negative integer to an ID in decimal notation.
// Negative numbers are programming errors and panic.
func ToID[T interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 |
		~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~uintptr
}](value T) dissy.ID {
	if value < 0 {
		panic(fmt.Errorf("cannot make an ID from negative integer %d", value))
	}
	return dissy.ID(strconv.FormatUint(uint64(value), 10))
}
