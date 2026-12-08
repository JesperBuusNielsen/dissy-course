package emulators

import (
	"fmt"
	"slices"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

// DISSYF NAMEDPATH ARBEmulator

// ARB emulates opaque broadcast among P1, P2, P3 and P4 with at most one
// statically corrupt party. Its honest callers use Bracha4's ordinary ports.
// DISSYF SNIPPET ARBState BEGIN
type ARB struct {
	sender      dissy.ID          // Sender named by the honest parties.
	message     dissy.Body        // nil until an honest input or output fixes it.
	outputGiven map[dissy.ID]bool // True for each recipient already served.
}

// DISSYF SNIPPET ARBState END

// arbParties lists the four endpoints whose honest behavior this functionality
// specifies.
func arbParties() []dissy.ID { return []dissy.ID{"P1", "P2", "P3", "P4"} }

// GetMenu offers deliveries to individual configured honest recipients. A fixed
// value becomes required once every honest participant has configured. With a
// corrupt sender the first honest delivery may fix the value.
// DISSYF SNIPPET ARBMenu BEGIN
func (arb *ARB) GetMenu(view *dissy.EmulatorView) dissy.EmulatorMenu {
	if !arb.readSender(view) {
		return nil
	}
	sender := arb.sender
	if arb.message == nil && view.Honest[sender] && configured(view, sender) {
		arb.message, _ = view.Inputs[sender].Get("msg")
	}

	allConfigured := allHonestConfigured(view)
	var menu dissy.EmulatorMenu
	for _, to := range arbParties() {
		if !view.Honest[to] || !configured(view, to) || arb.outputGiven[to] {
			continue
		}
		delivery := arb.delivery(view, to, arb.message)
		switch {
		case arb.message != nil && allConfigured:
			menu.Require(delivery, to)
		case arb.message != nil:
			menu.Offer(delivery) // The value is fixed, but delivery is still optional.
		case !view.Honest[sender]:
			menu.Offer(delivery) // The scheduler picks the first value.
		}
	}
	return menu
}

// DISSYF SNIPPET ARBMenu END

// Activate applies the scheduler's selected delivery and emits the value on
// that recipient's ordinary output port.
// DISSYF SNIPPET ARBActivate BEGIN
func (arb *ARB) Activate(choice dissy.EmulatorChoice, schedule dissy.Schedules) {
	to := dissy.ID(choice.ID) // ARB names each delivery by its recipient.
	if arb.message == nil {
		arb.message = choice.Value // First honest delivery from a corrupt sender.
	}
	schedule[to].Output("msg", arb.message)
	arb.outputGiven[to] = true
}

// DISSYF SNIPPET ARBActivate END

// configured reports whether this party supplied the sender input to its
// endpoint.
func configured(view *dissy.EmulatorView, party dissy.ID) bool {
	_, ok := view.Inputs[party].Get("sender")
	return ok
}

// allHonestConfigured tests the participation condition of Bracha's termination
// promise. The ideal functionality decides which deliveries it owes.
func allHonestConfigured(view *dissy.EmulatorView) bool {
	for _, party := range arbParties() {
		honest, joined := view.Honest[party]
		if !joined || (honest && !configured(view, party)) {
			return false
		}
	}
	return true
}

// readSender checks each honest caller's configuration as it becomes available.
// A delivery needs a known sender whose party has joined the binding.
func (arb *ARB) readSender(view *dissy.EmulatorView) bool {
	for _, input := range view.NewInputs {
		if view.Honest[input.Endpoint.Party] && !slices.Contains(arbParties(), input.Endpoint.Party) {
			view.Breakdown("ARB requires the fixed parties P1, P2, P3, P4")
			return false
		}
	}
	corrupt := 0
	for _, party := range arbParties() {
		honest, joined := view.Honest[party]
		if !joined {
			continue
		}
		if !honest {
			corrupt++
			continue
		}
		sender, present, valid := view.Inputs[party].GetAsQ[dissy.ID]("sender")
		if !present {
			continue
		}
		if !valid || !slices.Contains(arbParties(), sender) {
			view.Breakdown(fmt.Sprintf("honest party %s supplied an invalid ARB sender", party))
			return false
		}
		if arb.sender == "" {
			arb.sender = sender
			arb.outputGiven = make(map[dissy.ID]bool)
		} else if arb.sender != sender {
			view.Breakdown("honest parties supplied different ARB senders")
			return false
		}
	}
	if corrupt > 1 {
		view.Breakdown("four-party ARB permits at most one corrupt party")
		return false
	}
	_, joined := view.Honest[arb.sender]
	return joined
}

// delivery attaches the endpoints and source bead for the browser. A corrupt
// sender supplies no input. The first offer lets the scheduler pick any JSON.
func (arb *ARB) delivery(view *dissy.EmulatorView, to dissy.ID, message dissy.Body) dissy.EmulatorDecision {
	choice := dissy.EmulatorDecision{
		ID: string(to), MID: "msg", Kind: dissy.DeliverFromTo,
		From: dissy.Endpoint{SID: view.SID, Party: arb.sender}, To: dissy.Endpoint{SID: view.SID, Party: to},
		InputIndex: -1, Body: message,
	}
	if view.Honest[arb.sender] {
		choice.InputIndex = view.InputIndex(arb.sender, "msg")
	}
	if message == nil {
		choice.Arbitrary = true
		choice.Body = dissy.Body("null")
	}
	return choice
}
