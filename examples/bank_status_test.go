package examples

import (
	"context"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/payment"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bank"
)

func TestBankStatusIsPublicOnlyAfterPersistenceAndReplays(t *testing.T) {
	directory := t.TempDir()
	makeParty := func() (*dissy.Party, *dissy.Persist, *dissy.Scheduler) {
		t.Helper()
		party := NewBankServerParty("P1", bank.Config{NID: bank.NetworkID, Readers: []dissy.ID{"Reader1", "Reader2"}}, 4)
		party.SetTransport(dissy.NewInMemoryTransport())
		store, err := dissy.NewPersist(directory)
		if err != nil {
			t.Fatal(err)
		}
		if err := party.SetPersist(store); err != nil {
			t.Fatal(err)
		}
		scheduler := dissy.NewFIFOScheduler()
		return party, store, scheduler
	}
	party, store, scheduler := makeParty()
	scheduler.Attach(party)
	for _, sid := range []dissy.SID{"/base", "/base/bank", "/base"} {
		if err := party.Step(sid); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := party.Get("status"); ok {
		t.Fatal("volatile bank height escaped")
	}
	if _, err := party.Snapshot(); err != nil {
		t.Fatal(err)
	}
	if head, ok := party.GetAs[payment.Head]("status"); !ok || head.NID != bank.NetworkID || head.Height != 0 {
		t.Fatalf("persisted status = %+v, %v", head, ok)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	party, store, scheduler = makeParty()
	defer store.Close()
	if _, err := party.Restore(); err != nil {
		t.Fatal(err)
	}
	scheduler.Attach(party)
	if err := scheduler.RunUntilIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	if head, ok := party.GetAs[payment.Head]("status"); !ok || head.Height != 0 {
		t.Fatalf("restored status = %+v, %v", head, ok)
	}
}
