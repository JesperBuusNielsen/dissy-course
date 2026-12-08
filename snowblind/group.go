package snowblind

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"

	"github.com/bytemare/ecc"
)

// Suite identifies our concrete encoding and hash choices.
const Suite = "DISSY-Snowblind-cy-P384-SHA384-v1"

// Byte lengths of the suite's canonical fields and final signature.
const (
	PointSize     = 49
	ScalarSize    = 48
	SignatureSize = PointSize + 2*ScalarSize
)

const group = ecc.P384Sha384

// scalar is a coefficient modulo the order of the suite's P-384 group.
type scalar = ecc.Scalar

// point is an element of the group used for both commitments and signatures.
type point = ecc.Element

// H is independent of G: hash to the group, not to a known multiple of G.
var h = secondaryGenerator()

// secondaryGenerator derives the fixed second base H with the suite's
// hash-to-group operation.
func secondaryGenerator() *point {
	H, err := group.HashToGroup([]byte("H"), []byte(Suite+"/generator"))
	if err != nil || H.IsIdentity() {
		panic("snowblind: invalid secondary generator")
	}
	return H
}

// randomScalar samples canonical scalar encodings uniformly by rejection,
// excluding zero when the operation requires it.
func randomScalar(nonzero bool) *scalar {
	for {
		var candidate [ScalarSize]byte
		rand.Read(candidate[:])
		if s, err := decodeScalar(candidate[:], nonzero); err == nil {
			return s
		}
	}
}

// Hsig uses a separate domain and fixed-width fields. Counter zero is used
// unless hashing to the scalar field gives zero.
func hashChallenge(X *point, message []byte, R *point) *scalar {
	transcript := append(X.Encode(), R.Encode()...)
	transcript = binary.BigEndian.AppendUint64(transcript, uint64(len(message)))
	transcript = append(transcript, message...)
	for counter := uint64(0); ; counter++ {
		input := binary.BigEndian.AppendUint64(transcript, counter)
		e, err := group.HashToScalar(input, []byte(Suite+"/challenge"))
		if err != nil {
			panic(err) // The domain separation tag is a valid, fixed constant.
		}
		if !e.IsZero() {
			return e
		}
	}
}

// Allocate each result so the arithmetic in construction.go preserves its inputs.
func inverse(s *scalar) *scalar { return s.Copy().Invert() }

// mul multiplies two scalar coefficients modulo the group order.
func mul(a, b *scalar) *scalar { return a.Copy().Multiply(b) }

// base computes a scalar multiple of the standard generator G.
func base(s *scalar) *point { return group.Base().Multiply(s) }

// scale computes a scalar multiple of a given point, preserving the original
// point.
func scale(s *scalar, P *point) *point { return P.Copy().Multiply(s) }

// sum adds scalar coefficients modulo the group order.
func sum(terms ...*scalar) *scalar {
	result := group.NewScalar()
	for _, term := range terms {
		result.Add(term)
	}
	return result
}

// pointSum adds group elements, starting from the identity point.
func pointSum(terms ...*point) *point {
	result := group.NewElement()
	for _, term := range terms {
		result.Add(term)
	}
	return result
}

// decodePoint accepts the suite's fixed-width point encoding, including its
// distinguished encoding of the identity.
func decodePoint(encoded []byte) (*point, error) {
	if len(encoded) != PointSize {
		return nil, ErrEncoding
	}
	P := group.NewElement()
	if bytes.Equal(encoded, make([]byte, PointSize)) {
		return P, nil // Fixed-width encoding of the point at infinity.
	}
	if encoded[0] != 2 && encoded[0] != 3 {
		return nil, ErrEncoding
	}
	if err := P.Decode(encoded); err != nil {
		return nil, ErrEncoding
	}
	return P, nil
}

// decodeScalar accepts a canonical integer below the group order and, when
// requested, rejects zero.
func decodeScalar(encoded []byte, nonzero bool) (*scalar, error) {
	if len(encoded) != ScalarSize {
		return nil, ErrEncoding
	}
	// The same decoder also handles secret keys and fresh samples. Reduce with
	// fixed-width arithmetic and compare to reject values at or above the order.
	s := group.NewScalar()
	if err := s.DecodeWithReduction(encoded); err != nil {
		return nil, ErrEncoding
	}
	if subtle.ConstantTimeCompare(s.Encode(), encoded) != 1 || (nonzero && s.IsZero()) {
		return nil, ErrEncoding
	}
	return s, nil
}

// decodePublicKey additionally rules out the identity point as a signing public
// key.
func decodePublicKey(encoded PublicKey) (*point, error) {
	X, err := decodePoint(encoded)
	if err != nil || X.IsIdentity() {
		return nil, ErrEncoding
	}
	return X, nil
}
