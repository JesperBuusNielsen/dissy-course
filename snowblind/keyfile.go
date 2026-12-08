package snowblind

// MarshalBinary returns the canonical 48-byte big-endian secret scalar. Keep these bytes
// private; they permit arbitrary signatures. Signing-session randomness is never
// exported, so saving a long-lived key cannot reset a session's one-use guard.
func (key *PrivateKey) MarshalBinary() ([]byte, error) {
	if key == nil || key.x == nil {
		return nil, ErrKey
	}
	return key.x.Encode(), nil
}

// ParsePrivateKey imports a canonical, nonzero secret scalar. The result does
// not retain the caller's byte slice. This is a key format, not a session format.
func ParsePrivateKey(encoded []byte) (*PrivateKey, error) {
	x, err := decodeScalar(encoded, true)
	if err != nil {
		return nil, err
	}
	return &PrivateKey{x: x}, nil
}
