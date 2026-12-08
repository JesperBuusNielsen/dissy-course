package bank

import (
	"reflect"
	"testing"

	"github.com/JesperBuusNielsen/dissy-course/payment"
)

// Pure account-engine tests live in payment alongside the implementation shared
// by the dummy edge and Bank. These helpers support the actor boundary tests.
func assertStateBalance(t *testing.T, state *State, height uint64, account, want string) {
	t.Helper()
	got, ready := state.GetBalanceAtHeight(height, account)
	if !ready || got.String() != want {
		t.Fatalf("balance of %s at %d = %v, ready %t; want %s", account, height, got, ready, want)
	}
}

func assertTransactions(t *testing.T, got, want []payment.Transaction) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("transactions = %v; want %v", got, want)
	}
}
