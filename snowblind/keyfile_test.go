package snowblind

import (
	"bytes"
	"testing"
)

func TestPrivateKeyEncoding(t *testing.T) {
	key := GenerateKey()
	encoded, err := key.MarshalBinary()
	if err != nil || len(encoded) != ScalarSize {
		t.Fatalf("encode: %v", err)
	}
	copyKey, err := ParsePrivateKey(encoded)
	if err != nil || !bytes.Equal(key.Public(), copyKey.Public()) {
		t.Fatalf("round trip: %v", err)
	}
	original := bytes.Clone(key.Public())
	clear(encoded)
	if !bytes.Equal(key.Public(), original) || !bytes.Equal(copyKey.Public(), original) {
		t.Fatal("key aliased exported/input bytes")
	}
	for _, bad := range [][]byte{nil, make([]byte, ScalarSize), make([]byte, ScalarSize-1), make([]byte, ScalarSize+1), bytes.Repeat([]byte{255}, ScalarSize)} {
		if _, err := ParsePrivateKey(bad); err == nil {
			t.Fatal("accepted malformed/zero scalar")
		}
	}
	for _, empty := range []*PrivateKey{nil, {}} {
		if _, err := empty.MarshalBinary(); err == nil {
			t.Fatal("serialized empty key")
		}
	}
}
