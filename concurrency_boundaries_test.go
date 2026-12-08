package dissy

import (
	"fmt"
	"runtime"
	"sync"
	"testing"
)

func TestPartyAddActorsBatchIsAtomicToActorSnapshots(t *testing.T) {
	const (
		batchSize  = 32
		batchCount = 64
	)
	partyID := MustID("batchparty")
	party := &Party{
		me:     partyID,
		actors: make(map[SID]*actorRuntime),
	}

	started := make(chan struct{})
	stop := make(chan struct{})
	partial := make(chan int, 1)
	var observer sync.WaitGroup
	observer.Add(1)
	go func() {
		defer observer.Done()
		close(started)
		for {
			select {
			case <-stop:
				return
			default:
			}
			if count := len(party.actorSnapshot()); count%batchSize != 0 {
				select {
				case partial <- count:
				default:
				}
				return
			}
			runtime.Gosched()
		}
	}()
	<-started

	for batch := 0; batch < batchCount; batch++ {
		actors := make(map[Endpoint]*actorRuntime, batchSize)
		for index := 0; index < batchSize; index++ {
			sid := BaseSID.Child(MustID(fmt.Sprintf("batch%dactor%d", batch, index)))
			endpoint := Endpoint{SID: sid, Party: partyID}
			actors[endpoint] = &actorRuntime{endpoint: endpoint}
		}
		if err := party.addActorsBatch(actors); err != nil {
			close(stop)
			observer.Wait()
			t.Fatal(err)
		}
		runtime.Gosched()
	}
	close(stop)
	observer.Wait()

	select {
	case count := <-partial:
		t.Fatalf("Actor snapshot observed %d Actors, a prefix of a %d-Actor publication batch", count, batchSize)
	default:
	}
	if got, want := len(party.actorSnapshot()), batchSize*batchCount; got != want {
		t.Fatalf("published Actor count = %d, want %d", got, want)
	}
}
