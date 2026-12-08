package explorers

import (
	"strconv"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/broadcast"
	"github.com/JesperBuusNielsen/dissy-course/protocols/causal"
	"github.com/JesperBuusNielsen/dissy-course/util"
	"github.com/JesperBuusNielsen/dissy-course/webui"
)

// The example's wiring tells us where these bodies are stamped messages. A
// same-shaped body in an unrelated Broadcast or channel has no such contract.
func registerBodyPrinters(server *webui.Server) {
	// Only the agreement examples interpret these opaque Bracha bodies as bits.
	// A malformed adversarial value keeps its JSON/MID fallback; it is not
	// displayed as the zero that SVUP deliberately uses when consuming it.
	for _, kind := range []dissy.EventKind{dissy.EventInput, dissy.EventOutput} {
		server.RegisterBodyPrinter(webui.BodyScope{
			Protocol: "Bracha4", Ancestor: "SVUP4", Kind: kind, MID: "msg",
		}, func(bit util.Bit) string { return strconv.Itoa(int(bit)) })
	}

	// CausalDelivery removes the clock at its upper interface. Show the actual
	// sender/body arrival both on that arrow and when the base forwards it.
	for _, protocol := range []dissy.ID{"CausalDelivery", "base"} {
		server.RegisterBodyPrinter(webui.BodyScope{
			Protocol: protocol, Kind: dissy.EventOutput, MID: "arrivals",
		}, func(arrival broadcast.Arrival[string]) string {
			if !arrival.Sender.Valid() {
				return ""
			}
			return string(arrival.Sender) + ": " + arrival.Body
		})
	}
	server.RegisterPretty[causal.StampedMessage](webui.BodyScope{
		Protocol: "Broadcast", Ancestor: "CausalDelivery", Kind: dissy.EventInput, MID: "sendall",
	})
	server.RegisterBodyPrinter(webui.BodyScope{
		Protocol: "Broadcast", Ancestor: "CausalDelivery", Kind: dissy.EventOutput, MID: "arrivals",
	}, func(arrival broadcast.Arrival[causal.StampedMessage]) string {
		if !arrival.Sender.Valid() {
			return ""
		}
		return arrival.Body.Pretty()
	})
	for _, scope := range []webui.BodyScope{
		{Kind: dissy.EventInput, MID: "outgoing"},
		{Kind: dissy.EventOutput, MID: "arrivals"},
		{Kind: dissy.EventSend},
		{Kind: dissy.EventReceive},
	} {
		scope.Protocol, scope.Ancestor = "BufferedChannel", "CausalDelivery"
		server.RegisterPretty[causal.StampedMessage](scope)
	}
}
