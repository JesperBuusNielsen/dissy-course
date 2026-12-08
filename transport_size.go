package dissy

import (
	"encoding/json"
	"fmt"
)

const maximumJSONFrameSize = 1 << 20

// An unsendable local message is a programming failure, not a failed network
// attempt to retry forever. Peer input still uses ordinary rejecting decoders.
func outgoingPacketSizeError(mode TransportMode, packet Packet) error {
	if mode == TransportQUIC {
		_, err := encodeQUICHeader(packet)
		return err
	}
	if mode == transportTCPTest {
		frame, err := json.Marshal(packet)
		if err != nil {
			return err
		}
		if len(frame)+1 > maximumJSONFrameSize {
			return fmt.Errorf("JSON frame exceeds %d bytes", maximumJSONFrameSize)
		}
	}
	return nil
}

// oversizedPacketViolation records an unsendable local effect as a protocol
// programming error at the transport boundary.
func oversizedPacketViolation(packet Packet, err error) Violation {
	return Violation{Message: fmt.Sprintf("outgoing packet %s cannot be sent: %v", packet.Key(), err)}
}
