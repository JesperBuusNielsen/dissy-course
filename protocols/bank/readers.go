package bank

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/payment"
	"github.com/JesperBuusNielsen/dissy-course/protocols/reader"
	"github.com/JesperBuusNielsen/dissy-course/protocols/tob"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// routedRead pairs a request with the local ReaderServer child that should
// receive the eventual reply.
type routedRead struct {
	reader  dissy.ID
	request reader.ServerRequest
}

// readerState belongs to this bank replica. It retains reads for heights the
// replica has yet to reach and remembers the last height reported to its
// parent.
type readerState struct {
	// Requests that have yet to produce a reply, together with the return path.
	waitingReads []routedRead
	// Distinguishes the first report of height zero from a repeat of that height.
	statusSent bool
	// Last height reported on the public status stream.
	statusHeight uint64
}

// startReaders binds a separate local endpoint for each registered reader.
func (machine *Bank) startReaders(schedule *dissy.Schedule, config Config) {
	for _, id := range config.Readers {
		schedule.Type(id, "ReaderServer")
		schedule.Input(id, "config", reader.ServerConfig{NID: config.NID, ReaderID: id})
	}
}

// serveReaders takes authorized requests from the reader children and routes
// ready replies back to the originating child. Each future-height read waits
// independently.
func (machine *Bank) serveReaders(schedule *dissy.Schedule, config Config) {
	// Public operational telemetry contains no account data. The live root
	// forwards it; Party exposes that output only after persistence.
	if len(config.Readers) != 0 && (!machine.statusSent || machine.statusHeight != machine.state.Height) {
		schedule.Output("status", payment.Head{NID: config.NID, Height: machine.state.Height, TimeUTC: machine.state.LastTimeUTC})
		machine.statusSent, machine.statusHeight = true, machine.state.Height
	}
	for _, id := range config.Readers {
		for request := range util.Outputs[reader.ServerRequest](machine.Outputs, id, "request") {
			if request.Kind == "submit" {
				// ReaderServer verified this envelope; Bank still applies its normal
				// ingress check and TOB still carries the original signed bytes.
				item := tob.Payment(*request.Payment)
				if verifiedPayment(config.NID, item) != nil {
					schedule.Input("order", "ingress", item)
				}
				continue
			}
			machine.waitingReads = append(machine.waitingReads, routedRead{id, request})
		}
	}
	pending := machine.waitingReads[:0]
	for _, read := range machine.waitingReads {
		if reply, ready := machine.readerReply(config.NID, read.request); ready {
			schedule.Input(read.reader, "reply", reply)
		} else {
			pending = append(pending, read)
		}
	}
	clear(machine.waitingReads[len(pending):])
	machine.waitingReads = pending
}

// readerReply reads this replica's ledger. A false result means the requested
// prefix is still in the future at this replica.
func (machine *Bank) readerReply(nid string, request reader.ServerRequest) (reader.ServerReply, bool) {
	reply := reader.ServerReply{Result: reader.Result{ID: request.ID}, Kind: request.Kind}
	if request.Kind == "height" {
		reply.Head = &payment.Head{NID: nid, Height: machine.state.Height, TimeUTC: machine.state.LastTimeUTC}
		return reply, true
	}
	stamp, ready := machine.state.TimeAtHeight(request.Height)
	if !ready {
		return reply, false
	}
	head := payment.Head{NID: nid, Height: request.Height, TimeUTC: stamp}
	if request.Kind == "time" {
		reply.Head = &head
		return reply, true
	}
	// This is trusted local output from ReaderServer, which checked the signature
	// against its configured transport peer before forwarding the request.
	claim := dissy.Unmar[payment.ReadClaim](dissy.Body(request.Read.Payload))
	switch request.Kind {
	case payment.ReadBalance:
		balance, _ := machine.state.GetBalanceAtHeight(request.Height, claim.Account)
		reply.Balance = &payment.BalanceView{Head: head, Address: claim.Account, Balance: balance.String()}
	case payment.ReadTransactions:
		activity, _ := machine.state.GetTransactionsAtHeight(request.Height, claim.Account)
		reply.Transactions = &payment.TransactionsView{Head: head, Address: claim.Account, AccountTransactions: activity}
	}
	return reply, true
}
