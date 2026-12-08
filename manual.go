package dissy

import "fmt"

// SendInstruction is external control ingress for a statically corrupted
// Actor. The sender and SID are deliberately absent: they are fixed by the
// controlled Actor receiving the instruction.
type SendInstruction struct {
	To   ID     `json:"to"`
	MID  ID     `json:"mid"`
	Body string `json:"body"`
}

// ManualStateMachine is the framework's minimal StateMachine implementation
// for a statically corrupted Actor. An instruction only changes its private
// state, and Activate is the only method that may produce the requested Send
// effect.
type ManualStateMachine struct {
	Ports
	pending *SendInstruction
}

// NewManualStateMachine constructs the empty manually controlled actor used by
// corruption exercises.
func NewManualStateMachine() *ManualStateMachine { return &ManualStateMachine{} }

// Activate issues the instructed send as an ordinary actor effect and consumes the
// pending instruction.
func (machine *ManualStateMachine) Activate(schedule *Schedule) {
	if machine.pending == nil {
		return
	}
	instruction := *machine.pending
	machine.pending = nil
	schedule.Send(instruction.To, instruction.MID, instruction.Body)
}

// acceptInstruction records a single request for the next activation and rejects a
// second while one is pending.
func (machine *ManualStateMachine) acceptInstruction(instruction SendInstruction) error {
	if machine.pending != nil {
		return fmt.Errorf("manual actor already has a pending instruction")
	}
	machine.pending = &instruction
	return nil
}

// instructedStateMachine is the private instruction port used by Party control when
// an actor belongs to a corrupted party.
type instructedStateMachine interface {
	StateMachine
	acceptInstruction(SendInstruction) error
}
