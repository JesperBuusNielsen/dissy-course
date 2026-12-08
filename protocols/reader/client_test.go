package reader

import (
	"context"
	"strings"
	"testing"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/payment"
	"github.com/JesperBuusNielsen/dissy-course/protocols/buffered"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

var testConfig = Config{NID: "CSAUMAIN", ReaderID: "Reader1"}

type clientRoot struct {
	config Config
	dissy.Ports
	started dissy.Once
}

func (machine *clientRoot) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("endpoint", "ReaderClient")
		schedule.Input("endpoint", "config", machine.config)
	}
	for request := range util.Inputs[Request](machine.Inputs, "request") {
		schedule.Input("endpoint", "request", request)
	}
	for reply := range util.Outputs[Result](machine.Outputs, "endpoint", "reply") {
		schedule.Output("reply", reply)
	}
}

type scriptedPeer struct {
	dissy.Ports
	started dissy.Once
	respond func(ServerRequest) []any
}

func (machine *scriptedPeer) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type(machine.Me(), "BufferedChannel")
		schedule.Input(machine.Me(), "config", buffered.Config{Peer: testConfig.ReaderID})
	}
	for request := range util.Outputs[ServerRequest](machine.Outputs, machine.Me(), "arrivals") {
		for _, reply := range machine.respond(request) {
			schedule.Input(machine.Me(), "outgoing", reply)
		}
	}
}

type peerRoot struct {
	dissy.Ports
	started dissy.Once
}

func (machine *peerRoot) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("endpoint", "Peer")
		schedule.Input("endpoint", "start", true)
	}
}

func clientFixture(t *testing.T, respond func(dissy.ID, ServerRequest) []any) (*dissy.Party, *dissy.Scheduler) {
	t.Helper()
	return clientFixtureConfig(t, testConfig, respond)
}

func clientFixtureConfig(t *testing.T, config Config, respond func(dissy.ID, ServerRequest) []any) (*dissy.Party, *dissy.Scheduler) {
	t.Helper()
	transport := dissy.NewInMemoryTransport()
	scheduler := dissy.NewFIFOScheduler()
	library := dissy.NewLibrary()
	library.RegisterFactory("base", func() *clientRoot { return &clientRoot{config: config} })
	library.Register[ReaderClient]()
	library.Register[buffered.BufferedChannel]()
	client := dissy.NewParty(testConfig.ReaderID, library)
	client.SetTransport(transport)
	scheduler.Attach(client)
	for _, id := range config.Replicas.Servers() {
		library := dissy.NewLibrary()
		library.Register[peerRoot]("base")
		library.RegisterFactory("Peer", func() *scriptedPeer {
			return &scriptedPeer{respond: func(request ServerRequest) []any { return respond(id, request) }}
		})
		library.Register[buffered.BufferedChannel]()
		party := dissy.NewParty(id, library)
		party.SetTransport(transport)
		scheduler.Attach(party)
	}
	return client, scheduler
}

func idle(t *testing.T, scheduler *dissy.Scheduler) {
	t.Helper()
	if err := scheduler.RunUntilIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestHeadSelectsSecondHighestThenChecksTimestampAtThatHeight(t *testing.T) {
	stamp := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	var selected []uint64
	client, scheduler := clientFixture(t, func(id dissy.ID, request ServerRequest) []any {
		if id == "P4" {
			return nil // One unavailable bank never prevents the read.
		}
		reply := ServerReply{Result: Result{ID: replyID(request.ID)}, Kind: request.Kind}
		if request.Kind == "height" {
			height := map[dissy.ID]uint64{"P1": 7, "P2": 9, "P3": 1 << 60}[id]
			reply.Head = &payment.Head{NID: testConfig.NID, Height: height, TimeUTC: stamp.Add(10 * time.Hour)}
			return []any{reply}
		}
		selected = append(selected, request.Height)
		reply.Head = &payment.Head{NID: testConfig.NID, Height: request.Height, TimeUTC: stamp}
		if id == "P3" {
			reply.Head.TimeUTC = stamp.Add(time.Hour)
			return []any{"malformed", reply, reply, reply}
		}
		if id == "P2" {
			reply.Head.TimeUTC = stamp.In(time.FixedZone("other spelling", 7200))
		}
		return []any{reply}
	})
	if err := client.Input("request", Request{ID: "head1", Kind: "head"}); err != nil {
		t.Fatal(err)
	}
	idle(t, scheduler)
	result, ok := client.NextAs[Result]("reply")
	if !ok || result.Head == nil || result.Head.Height != 9 || !result.Head.TimeUTC.Equal(stamp) {
		t.Fatalf("quorum head = %+v, available=%t", result, ok)
	}
	for _, height := range selected {
		if height != 9 {
			t.Fatalf("timestamp was queried at height %d", height)
		}
	}
}

func TestOnePeerCannotProvideTwoQuorumVotes(t *testing.T) {
	client, scheduler := clientFixture(t, func(id dissy.ID, request ServerRequest) []any {
		if request.Kind == "height" {
			return []any{ServerReply{Result: Result{ID: replyID(request.ID), Head: &payment.Head{NID: testConfig.NID}}, Kind: "height"}}
		}
		if id != "P1" {
			return nil
		}
		reply := ServerReply{Result: Result{ID: replyID(request.ID), Head: &payment.Head{NID: testConfig.NID}}, Kind: "time"}
		return []any{reply, reply, reply}
	})
	if err := client.Input("request", Request{ID: "onePeer", Kind: "head"}); err != nil {
		t.Fatal(err)
	}
	idle(t, scheduler)
	if reply, ok := client.NextAs[Result]("reply"); ok {
		t.Fatalf("one peer impersonated a quorum: %+v", reply)
	}
}

func TestHeadCompletesWithOnlyTwoMatchingFixedHeightReplies(t *testing.T) {
	stamp := time.Date(2027, 1, 4, 12, 0, 0, 0, time.UTC)
	client, scheduler := clientFixture(t, func(id dissy.ID, request ServerRequest) []any {
		if id == "P4" || (request.Kind == "time" && id == "P3") {
			return nil
		}
		head := &payment.Head{NID: testConfig.NID, Height: 6}
		if request.Kind == "time" {
			head.TimeUTC = stamp
		}
		return []any{ServerReply{Result: Result{ID: replyID(request.ID), Head: head}, Kind: request.Kind}}
	})
	if err := client.Input("request", Request{ID: "twoMatching", Kind: "head"}); err != nil {
		t.Fatal(err)
	}
	idle(t, scheduler)
	result, ok := client.NextAs[Result]("reply")
	if !ok || result.Head == nil || result.Head.Height != 6 || !result.Head.TimeUTC.Equal(stamp) {
		t.Fatalf("three heights and two matching times should complete the read: %+v, available=%t", result, ok)
	}
}

func TestCompletedRequestRetryReusesResultButChangedRequestDoesNot(t *testing.T) {
	requests := 0
	client, scheduler := clientFixture(t, func(id dissy.ID, request ServerRequest) []any {
		requests++
		return []any{ServerReply{Result: Result{ID: replyID(request.ID), Head: &payment.Head{NID: testConfig.NID}}, Kind: request.Kind}}
	})
	request := Request{ID: "same", Kind: "head"}
	_ = client.Input("request", request)
	idle(t, scheduler)
	before := requests
	_, _ = client.NextAs[Result]("reply")
	_ = client.Input("request", request)
	_ = client.Input("request", Request{ID: "same", Kind: "submit"})
	idle(t, scheduler)
	retry, ok := client.NextAs[Result]("reply")
	if !ok || retry.Head == nil || retry.Error != "" || requests != before {
		t.Fatalf("retry performed new work: %+v requests=%d want=%d", retry, requests, before)
	}
	changed, ok := client.NextAs[Result]("reply")
	if !ok || changed.Error == "" || changed.Head != nil {
		t.Fatalf("changed request reused cached data: %+v", changed)
	}
}

func TestCompactWireCorrelationPreservesArbitraryLocalRequestID(t *testing.T) {
	client, scheduler := clientFixture(t, func(id dissy.ID, request ServerRequest) []any {
		return []any{ServerReply{Result: Result{ID: replyID(request.ID), Head: &payment.Head{NID: testConfig.NID}}, Kind: request.Kind}}
	})
	id := strings.Repeat("long-client-identifier:", 4096)
	if err := client.Input("request", Request{ID: id, Kind: "head"}); err != nil {
		t.Fatal(err)
	}
	idle(t, scheduler)
	result, ok := client.NextAs[Result]("reply")
	if !ok || result.ID != id || result.Head == nil {
		t.Fatalf("compact correlation changed the local interface: available=%t ID length=%d", ok, len(result.ID))
	}
}

func TestReader7HeightAndMatchingReplies(t *testing.T) {
	config := Config{NID: "GROUP7", ReaderID: testConfig.ReaderID, Replicas: 7}
	stamp := time.Date(2027, 4, 1, 0, 0, 0, 0, time.UTC)
	// The only five height replies include two arbitrary high values. At the
	// selected height, the two dishonest signers agree on a fabricated time.
	for _, honestAnswers := range []int{2, 3} {
		client, scheduler := clientFixtureConfig(t, config, func(id dissy.ID, request ServerRequest) []any {
			heights := map[dissy.ID]uint64{"P1": 900, "P2": 901, "P3": 7, "P4": 9, "P5": 8}
			h, live := heights[id]
			if !live {
				return nil
			}
			head := &payment.Head{NID: config.NID, Height: h}
			if request.Kind == "time" {
				if request.Height != 9 {
					t.Fatalf("selected height %d, want third-highest 9", request.Height)
				}
				if honestAnswers == 2 && id == "P5" {
					return nil
				}
				head.Height, head.TimeUTC = request.Height, stamp
				if id == "P1" || id == "P2" {
					head.TimeUTC = stamp.Add(time.Hour)
				}
			}
			reply := ServerReply{Result: Result{ID: replyID(request.ID), Head: head}, Kind: request.Kind}
			return []any{reply, reply} // Repetition never increases the quorum.
		})
		if err := client.Input("request", Request{ID: "head", Kind: "head"}); err != nil {
			t.Fatal(err)
		}
		idle(t, scheduler)
		result, ok := client.NextAs[Result]("reply")
		if honestAnswers == 2 && ok {
			t.Fatalf("two matching replies sufficed: %+v", result)
		}
		if honestAnswers == 3 && (!ok || result.Head == nil || result.Head.Height != 9 || !result.Head.TimeUTC.Equal(stamp)) {
			t.Fatalf("five heights, three matching times: got %+v, available %t", result, ok)
		}
	}
}
