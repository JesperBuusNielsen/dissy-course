package reader

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/payment"
	"github.com/JesperBuusNielsen/dissy-course/protocols/buffered"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// ReaderServer is the bank-side endpoint. Its sole channel peer comes from
// trusted Bank configuration, not from a peer-supplied claimed identity.
type ReaderServer struct {
	dissy.Ports
	started dissy.Once
}

// Activate verifies incoming wallet requests before forwarding them to the
// local bank and sends the bank's replies back to the registered reader.
func (machine *ReaderServer) Activate(schedule *dissy.Schedule) {
	config, ok := machine.Inputs.GetAs[ServerConfig]("config")
	if !ok {
		return
	}
	if machine.started.First() {
		checkReaderIdentity(config.NID, config.ReaderID)
		if config.ReaderID == machine.Me() {
			panic(dissy.Violation{Message: "reader and bank server identities must differ"})
		}
		schedule.Type(machine.Me(), "BufferedChannel")
		schedule.Input(machine.Me(), "config", buffered.Config{Peer: config.ReaderID})
	}
	for body := range util.Outputs[dissy.Body](machine.Outputs, machine.Me(), "arrivals") {
		request, ok := dissy.UnmarQ[ServerRequest](body)
		if !ok || request.ID == "" {
			continue
		}
		// Never reflect a peer-sized ID into a larger outgoing reply. The signed
		// owner's RequestID inside Read.Payload is neither changed nor limited.
		request.ID = replyID(request.ID)
		// Height discovery and fixed-height ledger time contain no account data.
		if request.Kind == "height" || request.Kind == "time" {
			if request.Read == nil && request.Payment == nil {
				schedule.Output("request", request)
			}
			continue
		}
		claim, err := request.Request.validate(config.NID, config.ReaderID)
		if err != nil || request.Kind == "head" {
			continue // A registered edge is not authority to read an account.
		}
		if request.Kind == payment.ReadBalance || request.Kind == payment.ReadTransactions {
			// The signed height is authoritative; the outer field cannot replace it.
			request.Height = claim.Height
		}
		schedule.Output("request", request)
	}
	for reply := range util.Inputs[ServerReply](machine.Inputs, "reply") {
		schedule.Input(machine.Me(), "outgoing", reply)
	}
}
