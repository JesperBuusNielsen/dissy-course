package causal

import (
	"bytes"
	"encoding/json"
)

// Pretty keeps the causal stamp before the publication body in compact browser
// labels. The original stamped message remains available as JSON on hover.
func (message StampedMessage) Pretty() string {
	if message.VC == nil || !json.Valid(message.Body) {
		return ""
	}
	clock := message.VC.Pretty()
	if clock == "" {
		return ""
	}
	var body string
	if json.Unmarshal(message.Body, &body) != nil || bytes.Equal(bytes.TrimSpace(message.Body), []byte("null")) {
		var compact bytes.Buffer
		if json.Compact(&compact, message.Body) != nil {
			return ""
		}
		body = compact.String()
	}
	return clock + " " + body
}
