package reader

import (
	"crypto/sha256"
	"encoding/hex"
)

// replyID correlates a response without reflecting an arbitrarily large
// peer-controlled request ID into it. Local request IDs and owner-signed claims
// remain unchanged; both endpoints derive this compact wire-only identifier.
func replyID(requestID string) string {
	digest := sha256.Sum256([]byte(requestID))
	return hex.EncodeToString(digest[:])
}
