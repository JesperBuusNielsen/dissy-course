package util

import (
	"bytes"
	"errors"
)

// Bit is the numeric binary value 0 or 1. Its JSON representation is a number,
// including on local interfaces, the wire, and recorded Choice events.
// GetAsZ[Bit] interprets a non-bit body as 0; strict decoding rejects it.
type Bit uint8

// MarshalJSON emits the protocol's numeric bit encoding and rejects invalid Bit
// values before they leave the actor.
func (bit Bit) MarshalJSON() ([]byte, error) {
	if bit > 1 {
		return nil, errors.New("bit must be 0 or 1")
	}
	return []byte{'0' + byte(bit)}, nil
}

// UnmarshalJSON accepts the literal JSON numbers 0 and 1 used by the voting
// protocols.
func (bit *Bit) UnmarshalJSON(body []byte) error {
	switch string(bytes.TrimSpace(body)) {
	case "0":
		*bit = 0
	case "1":
		*bit = 1
	default:
		return errors.New("bit must be 0 or 1")
	}
	return nil
}
