package examples

import (
	"slices"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/payment"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bank"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bracha"
	"github.com/JesperBuusNielsen/dissy-course/protocols/buffered"
	"github.com/JesperBuusNielsen/dissy-course/protocols/reader"
	"github.com/JesperBuusNielsen/dissy-course/protocols/svup"
	"github.com/JesperBuusNielsen/dissy-course/protocols/tob"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// BankServerLibrary fixes executable roles in Go; only public network and
// registered peer identities come from deployment configuration. Reuse the same
// factory configuration when restoring its Party from persistence.
func BankServerLibrary(config bank.Config, replicas reader.ReplicaCount) *dissy.Library {
	config.Readers = slices.Clone(config.Readers)
	config.Check()
	servers := replicas.Servers()
	for _, id := range config.Readers {
		if slices.Contains(servers, id) {
			panic(dissy.Violation{Message: "reader and bank server identities must differ"})
		}
	}
	library := dissy.NewLibrary()
	library.RegisterFactory("base", func() *liveBankApplication { return &liveBankApplication{config: config} })
	library.Register[bank.Bank]()
	if replicas == 7 {
		registerBank7(library)
	} else {
		library.Register[tob.ThreeBracha]("TOB")
		library.Register[bracha.Bracha4]()
		library.Register[svup.SVUP4]()
		library.Register[svup.ABA4]()
	}
	library.Register[reader.ReaderServer]()
	library.Register[buffered.BufferedChannel]()
	return library
}

// registerBank7 is the assembly point for the group's completed protocols.
func registerBank7(library *dissy.Library) {
}

// NewBankServerParty constructs one named replica with the library used by the
// live bank. Its caller supplies transport, persistence and scheduling.
func NewBankServerParty(me dissy.ID, config bank.Config, replicas reader.ReplicaCount) *dissy.Party {
	if !slices.Contains(replicas.Servers(), me) {
		panic(dissy.Violation{Message: "bank server ID is outside the configured replica group"})
	}
	return dissy.NewParty(me, BankServerLibrary(config, replicas))
}

// ReaderLibrary places ReaderClient at the same SID as each server's
// ReaderServer: /base/bank/<readerID>. Root requests and results are streams.
func ReaderLibrary(config reader.Config) *dissy.Library {
	config.Check()
	library := dissy.NewLibrary()
	library.RegisterFactory("base", func() *readerRoot { return &readerRoot{config: config} })
	library.RegisterFactory("ReaderGroup", func() *readerGroup { return &readerGroup{config: config} })
	library.Register[reader.ReaderClient]()
	library.Register[buffered.BufferedChannel]()
	return library
}

// NewReaderParty constructs the registered reader party whose root streams the
// web server uses.
func NewReaderParty(config reader.Config) *dissy.Party {
	return dissy.NewParty(config.ReaderID, ReaderLibrary(config))
}

// liveBankApplication is the base of a deployed replica. It starts the bank and
// exposes the public ledger head to monitoring through a root output.
type liveBankApplication struct {
	dissy.Ports
	started dissy.Once
	config  bank.Config
}

// Activate configures the bank once and forwards its status updates.
func (machine *liveBankApplication) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("bank", "Bank")
		schedule.Input("bank", "config", machine.config)
	}
	for status := range util.Outputs[payment.Head](machine.Outputs, "bank", "status") {
		schedule.Output("status", status)
	}
}

// readerRoot is the reader party's base actor. It exposes request and reply
// streams to the web server and starts the bank-named child of the shared
// session path.
type readerRoot struct {
	dissy.Ports
	started dissy.Once
	config  reader.Config
}

// Activate starts the local reader group and bridges the root streams to it.
func (machine *readerRoot) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("bank", "ReaderGroup")
		schedule.Input("bank", "start", true)
	}
	forwardReaderStreams(schedule, machine.Ports, "bank")
}

// readerGroup places this reader's quorum actor at the same session path as its
// registered reader endpoint on each bank replica.
type readerGroup struct {
	dissy.Ports
	started dissy.Once
	config  reader.Config
}

// Activate configures the ReaderClient child under the registered reader ID and
// passes requests and replies through.
func (machine *readerGroup) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type(machine.config.ReaderID, "ReaderClient")
		schedule.Input(machine.config.ReaderID, "config", machine.config)
	}
	forwardReaderStreams(schedule, machine.Ports, machine.config.ReaderID)
}

// forwardReaderStreams forwards each unread request down one level and each
// reply up one level. The quorum calculation belongs to ReaderClient.
func forwardReaderStreams(schedule *dissy.Schedule, ports dissy.Ports, child dissy.ID) {
	for request := range util.Inputs[reader.Request](ports.Inputs, "request") {
		schedule.Input(child, "request", request)
	}
	for reply := range util.Outputs[reader.Result](ports.Outputs, child, "reply") {
		schedule.Output("reply", reply)
	}
}
