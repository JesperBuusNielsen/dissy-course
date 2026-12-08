package reader

import (
	"encoding/json"
	"maps"
	"slices"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/payment"
	"github.com/JesperBuusNielsen/dissy-course/protocols/buffered"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// pendingRequest tracks one wallet operation inside the reader actor. Height
// discovery collects replica reports, then compares replies for one selected
// prefix. Keeping this state per request lets another wallet read proceed
// independently.
type pendingRequest struct {
	request Request
	// Encoding of the original request, used to detect reuse of its local ID with
	// different contents.
	identity string
	// Verified owner claim for an account read.
	claim payment.ReadClaim
	// Kind of replica reply this operation currently needs.
	stage string
	// Fixed height from the signed claim or from public height discovery.
	height uint64
	// First height reported by each responding replica during discovery.
	heights map[dissy.ID]uint64
	// Normalized answer from each responding replica at the fixed height.
	votes map[dissy.ID]string
	// Retained after completion so an identical retry gets the same answer.
	result *Result
}

// ReaderClient is the quorum actor at a registered reader. Its parent supplies
// wallet operations on request and receives completed results on reply. Each
// operation tracks its own replica responses, so a read at a future height
// leaves other requests free to complete.
type ReaderClient struct {
	dissy.Ports
	started dissy.Once
	// Wallet-facing request ID to operation, including completed requests.
	requests map[string]*pendingRequest
	// Wire reply ID to the same operation, for responses arriving from replicas.
	replies map[string]*pendingRequest
}

// Activate accepts requests from the reader's parent and passes replies from
// each authenticated channel to the corresponding quorum calculation.
func (machine *ReaderClient) Activate(schedule *dissy.Schedule) {
	config, ok := machine.Inputs.GetAs[Config]("config")
	if !ok {
		return
	}
	if machine.started.First() {
		config.Check()
		machine.requests = make(map[string]*pendingRequest)
		machine.replies = make(map[string]*pendingRequest)
		for _, server := range config.Replicas.Servers() {
			schedule.Type(server, "BufferedChannel")
			schedule.Input(server, "config", buffered.Config{Peer: server})
		}
	}
	for request := range util.Inputs[Request](machine.Inputs, "request") {
		machine.accept(schedule, config, request)
	}
	for _, server := range config.Replicas.Servers() {
		for body := range util.Outputs[dissy.Body](machine.Outputs, server, "arrivals") {
			reply, ok := dissy.UnmarQ[ServerReply](body)
			if !ok {
				continue
			}
			machine.collect(schedule, config, server, reply)
		}
	}
}

// accept validates an operation, remembers its local identity for retries, and
// sends it to the bank replicas. A repeat can reuse a finished result.
func (machine *ReaderClient) accept(schedule *dissy.Schedule, config Config, request Request) {
	encoded, _ := json.Marshal(request)
	if old := machine.requests[request.ID]; old != nil {
		if old.identity != string(encoded) {
			schedule.Output("reply", Result{ID: request.ID, Error: "request ID was reused with different contents"})
		} else if old.result != nil {
			schedule.Output("reply", *old.result)
		}
		return
	}
	claim, err := request.validate(config.NID, config.ReaderID)
	if err != nil {
		schedule.Output("reply", Result{ID: request.ID, Error: err.Error()})
		return
	}
	pending := &pendingRequest{
		request: request, identity: string(encoded), claim: claim, stage: request.Kind,
		height: claim.Height, heights: make(map[dissy.ID]uint64), votes: make(map[dissy.ID]string),
	}
	machine.requests[request.ID] = pending
	machine.replies[replyID(request.ID)] = pending
	if request.Kind == "head" {
		pending.stage = "height"
	}
	pending.send(schedule, config.Replicas)
	if request.Kind == "submit" {
		pending.finish(schedule, Result{ID: request.ID, Queued: true})
	}
}

// send gives each replica's channel the same request for the current stage and
// height.
func (pending *pendingRequest) send(schedule *dissy.Schedule, replicas ReplicaCount) {
	request := ServerRequest{Request: pending.request, Height: pending.height}
	request.Kind = pending.stage
	for _, server := range replicas.Servers() {
		schedule.Input(server, "outgoing", request)
	}
}

// collect correlates a replica's reply with the pending stage before admitting
// it to that stage's tally.
func (machine *ReaderClient) collect(schedule *dissy.Schedule, config Config, server dissy.ID, reply ServerReply) {
	pending := machine.replies[reply.ID]
	if pending == nil || pending.result != nil || reply.Kind != pending.stage || reply.Error != "" {
		return
	}
	if pending.stage == "height" {
		pending.collectHeight(schedule, config, server, reply.Head)
		return
	}
	pending.collectAtHeight(schedule, config, server, reply)
}

// Select the median of the first 2f+1 distinct height reports. At least one
// honest replica has reached that height, even if f reports exaggerate it.
func (pending *pendingRequest) collectHeight(schedule *dissy.Schedule, config Config, server dissy.ID, head *payment.Head) {
	if head == nil || head.NID != config.NID {
		return
	}
	if _, exists := pending.heights[server]; exists {
		return
	}
	pending.heights[server] = head.Height
	f := config.Replicas.faults()
	if len(pending.heights) == 2*f+1 {
		heights := slices.Sorted(maps.Values(pending.heights))
		pending.height, pending.stage = heights[f], "time"
		pending.send(schedule, config.Replicas)
	}
}

// At a fixed height, f+1 matching answers include an honest replica's answer.
func (pending *pendingRequest) collectAtHeight(schedule *dissy.Schedule, config Config, server dissy.ID, reply ServerReply) {
	result, key, ok := pending.normalizeReply(config, reply)
	if !ok {
		return
	}
	if _, exists := pending.votes[server]; exists {
		return
	}
	pending.votes[server] = key
	count := 0
	for _, vote := range pending.votes {
		if vote == key {
			count++
		}
	}
	if count >= config.Replicas.faults()+1 {
		pending.finish(schedule, result)
	}
}

// finish caches the result for retries and emits it to the parent on the reply
// stream.
func (pending *pendingRequest) finish(schedule *dissy.Schedule, result Result) {
	pending.result = &result
	schedule.Output("reply", result)
}
