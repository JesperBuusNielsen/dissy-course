package examples

import (
	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/payment"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bank"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bracha"
	"github.com/JesperBuusNielsen/dissy-course/protocols/svup"
	"github.com/JesperBuusNielsen/dissy-course/protocols/tob"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// bankScenario is prepared before the parties run. Their base factories share
// the signed test inputs so replay does not regenerate account keys or
// signatures.
type bankScenario struct {
	// Account observed by the historical balance requests.
	account string
	// Signed payments submitted at the start by P1.
	initial []payment.SignedPayment
	// Signed payment submitted once P1 observes height three.
	funding payment.SignedPayment
}

// The application first submits three payments at P1 only. Once height three
// is reached, it submits the funding needed by the postponed payment. Reads
// for heights not yet reached have already been submitted at every replica.
type bankApplication struct {
	dissy.Ports
	started  dissy.Once
	scenario bankScenario
}

// Activate submits at P1 and requests historical balances at all replicas. The
// funding payment is triggered by an observed height.
func (machine *bankApplication) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("bank", "Bank")
		schedule.Input("bank", "config", bank.Config{NID: bank.NetworkID})
		for _, height := range []uint64{0, 1, 2, 3, 4} {
			schedule.Input("bank", "GetBalance", bank.BalanceRequest{
				RequestID: string(util.ToID(int(height))), Height: height, Account: machine.scenario.account,
			})
		}
		if machine.Me() == "P1" {
			for _, transaction := range machine.scenario.initial {
				schedule.Input("bank", "ingress", transaction)
			}
		}
	}
	for reply := range util.Outputs[bank.BalanceReply](machine.Outputs, "bank", "GetBalance") {
		schedule.Output("balances", reply)
		if machine.Me() == "P1" && reply.Height == 3 {
			schedule.Input("bank", "ingress", machine.scenario.funding)
		}
		if reply.Height == 4 {
			schedule.Input("bank", "GetHeight", bank.HeightRequest{RequestID: "final"})
		}
	}
	for reply := range util.Outputs[bank.HeightReply](machine.Outputs, "bank", "GetHeight") {
		schedule.Output("heights", reply)
	}
}

// ConstructBankParties creates four fresh replicas without choosing Transport
// or Scheduler. Keys and signatures are generated before any actor runs;
// factories reuse this immutable scenario during replay of this execution.
// DISSYF NAMEDPATH BankParties
func ConstructBankParties() ([]*dissy.Party, error) {
	return constructBankParties(func(library *dissy.Library) {
		library.Register[tob.FourBracha]("TOB")
	})
}

// ConstructThreeBrachaBankParties keeps the same Bank and application, selecting
// proposal broadcasts through four binary agreements instead of waiting for all
// four proposals. Three honest replicas can progress when the fourth is silent.
func ConstructThreeBrachaBankParties() ([]*dissy.Party, error) {
	return constructBankParties(func(library *dissy.Library) {
		library.Register[tob.ThreeBracha]("TOB")
		library.Register[svup.SVUP4]()
		library.Register[svup.ABA4]()
	})
}

// constructBankParties builds the same scenario and bank for each ordering
// experiment. The caller supplies the library bindings for TOB and its
// children.
func constructBankParties(registerTOB func(*dissy.Library)) ([]*dissy.Party, error) {
	scenario, err := newBankScenario()
	if err != nil {
		return nil, err
	}
	var parties []*dissy.Party
	for _, id := range []dissy.ID{"P1", "P2", "P3", "P4"} {
		library := dissy.NewLibrary()
		library.RegisterFactory("base", func() *bankApplication {
			return &bankApplication{scenario: scenario}
		})
		library.Register[bank.Bank]()
		registerTOB(library)
		library.Register[bracha.Bracha4]()
		parties = append(parties, dissy.NewParty(id, library))
	}
	return parties, nil
}
