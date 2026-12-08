package dissy

import (
	"fmt"
	"time"
)

const (
	initialRetryDelay = 10 * time.Millisecond
	maximumRetryDelay = time.Minute
)

// validateOutgoingPacket checks the local transport's framing contract before
// writing a message or ACK to a stream.
func validateOutgoingPacket(packet Packet) error {
	if !packet.validHeader() {
		return fmt.Errorf("invalid outgoing packet: %+v", packet)
	}
	if packet.Kind == PacketMessage {
		if _, valid := packet.messageBody(); !valid {
			return fmt.Errorf("invalid outgoing message packet: %+v", packet)
		}
		return nil
	}
	if !packet.validACK() {
		return fmt.Errorf("invalid outgoing ACK packet: %+v", packet)
	}
	return nil
}

// retryDelay spaces delivery attempts with a capped backoff. Waiting changes when
// the next attempt starts. The send remains owed.
func retryDelay(attempts uint64) time.Duration {
	delay := initialRetryDelay
	for attempt := uint64(1); attempt < attempts && delay < maximumRetryDelay; attempt++ {
		if delay > maximumRetryDelay/2 {
			return maximumRetryDelay
		}
		delay *= 2
	}
	return min(delay, maximumRetryDelay)
}
