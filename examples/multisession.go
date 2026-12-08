package examples

import dissy "github.com/JesperBuusNielsen/dissy-course"

var multisessionParties = []dissy.ID{"party1", "party2"}

// multisessionApplication starts two exchanges at the same party. Distinct
// child names give each exchange its own session.
type multisessionApplication struct {
	dissy.Ports
	started dissy.Once
}

// Activate configures each child with its input and ends the parent after
// seeing both results.
func (machine *multisessionApplication) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("session1", "Exchange")
		schedule.Input("session1", "start", initialMessage(machine.Me(), "session1"))
		schedule.Type("session2", "Exchange")
		schedule.Input("session2", "start", initialMessage(machine.Me(), "session2"))
		return
	}

	_, first := machine.Outputs.GetAs[string]("session1", "result")
	_, second := machine.Outputs.GetAs[string]("session2", "result")
	if first && second {
		schedule.Terminate()
	}
}

// initialMessage supplies distinguishable contents to the two otherwise
// identical exchanges.
func initialMessage(party, session dissy.ID) string {
	if party == "party2" {
		return "ready"
	}
	if session == "session1" {
		return "red"
	}
	return "blue"
}

// exchange is the request-and-reply child in each session. The same message IDs
// can be used in both children because their SIDs differ.
type exchange struct {
	dissy.Ports
	// Guards initial listens and the first send in this session.
	started dissy.Once
	// The receiving party sends a single acknowledgment.
	responded dissy.Once
	// The requesting party publishes the acknowledgment to its parent once.
	reported dissy.Once
}

// Activate performs the local role in the exchange and reports the result to
// this session's own parent.
func (machine *exchange) Activate(schedule *dissy.Schedule) {
	input, ok := machine.Inputs.GetAs[string]("start")
	if !ok {
		return
	}

	if machine.started.First() {
		switch machine.Me() {
		case "party1":
			schedule.ListenAs[string]("party2", "reply")
			schedule.Send("party2", "message", input)
		case "party2":
			schedule.ListenAs[string]("party1", "message")
		}
		return
	}

	switch machine.Me() {
	case "party1":
		if body, ok := machine.Messages.GetAs[string]("party2", "reply"); ok && machine.reported.First() {
			schedule.Output("result", body)
			schedule.Terminate()
		}
	case "party2":
		if body, ok := machine.Messages.GetAs[string]("party1", "message"); ok && machine.responded.First() {
			schedule.Send("party1", "reply", "ack "+body)
			schedule.Output("result", body)
			schedule.Terminate()
		}
	}
}

// ConstructMultisessionParties creates two Parties whose applications start
// sibling Exchange sessions. Each session deliberately reuses the same message IDs.
func ConstructMultisessionParties() []*dissy.Party {
	var parties []*dissy.Party
	for _, id := range multisessionParties {
		library := dissy.NewLibrary()
		library.Register[multisessionApplication]("base")
		library.Register[exchange]("Exchange")
		party := dissy.NewParty(id, library)
		parties = append(parties, party)
	}
	return parties
}
