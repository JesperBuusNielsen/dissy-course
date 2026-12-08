package dissy

import "testing"

func TestFailureClosureDeduplicatesSharedTransports(t *testing.T) {
	transport := &countingSetupTransport{Transport: NewInMemoryTransport()}
	p1, p2 := NewParty("P1"), NewParty("P2")
	p1.SetTransport(transport)
	p2.SetTransport(transport)
	closePartyTransports([]*Party{p1, p2})
	if transport.closes != 1 {
		t.Fatalf("shared Transport closed %d times", transport.closes)
	}
}

type countingSetupTransport struct {
	Transport
	closes int
}

func (transport *countingSetupTransport) Close() error {
	transport.closes++
	return transport.Transport.Close()
}
