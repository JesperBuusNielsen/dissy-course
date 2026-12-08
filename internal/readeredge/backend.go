// Package readeredge adapts HTTP calls to recorded DISSY root inputs. All
// quorum decisions belong to protocols/reader; this code only correlates I/O.
package readeredge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/payment"
	"github.com/JesperBuusNielsen/dissy-course/protocols/reader"
	"github.com/JesperBuusNielsen/dissy-course/wallet"
)

// Backend connects the wallet’s HTTP handlers to the reader Party’s base actor. An HTTP
// request becomes an input on "request". The answer comes back through the durable
// "reply" output stream. The reader actor sends to the replicas and counts their replies.
type Backend struct {
	party   *dissy.Party
	network wallet.NetworkInfo
	mu      sync.Mutex
	// One cursor drains all durable replies. The mutex protects this cursor and both
	// request tables across concurrent HTTP handlers.
	outputs *dissy.Stream[reader.Result]
	// Request ID to the exact encoded reader request admitted in this process.
	// Reusing the ID with different data is an error.
	admitted map[string]string
	// Replies indexed by ID so one caller can drain the shared stream without
	// consuming another caller’s answer.
	results map[string]reader.Result
}

// New binds an adapter to one running Party process. After process restore (or
// an explicit INMEM crash in a test), construct a fresh adapter as well.
func New(party *dissy.Party, nid string) *Backend {
	if !party.PersistenceEnabled() {
		panic("reader HTTP replies require persistence")
	}
	return &Backend{party: party, network: wallet.NetworkInfo{NID: nid, ReaderID: string(party.Me())},
		outputs: party.StreamAs[reader.Result]("reply"), admitted: make(map[string]string), results: make(map[string]reader.Result)}
}

// Network tells the wallet which network and registered reader this endpoint serves.
// The wallet includes both identities in signed account reads.
func (edge *Backend) Network() wallet.NetworkInfo { return edge.network }

// exchange appends a reader request to the base actor and waits for a persisted reply
// with the same ID. Concurrent HTTP retries share the request. Canceling the caller’s
// context ends its wait. The Party can still finish work it already admitted.
func (edge *Backend) exchange(ctx context.Context, request reader.Request) (reader.Result, error) {
	encoded, err := json.Marshal(request)
	if err != nil {
		return reader.Result{}, err
	}
	for {
		if err := ctx.Err(); err != nil {
			return reader.Result{}, err
		}
		changed := edge.party.Changed() // Subscribe before inspecting outputs: no lost wakeup.
		edge.mu.Lock()
		for {
			result, ok := edge.outputs.Next()
			if !ok {
				break
			}
			edge.results[result.ID] = result
		}
		previous, admitted := edge.admitted[request.ID]
		if admitted && previous != string(encoded) {
			edge.mu.Unlock()
			return reader.Result{}, fmt.Errorf("request identifier reused with different data")
		}
		// Even after restart, re-admission is safe: the actor reconstructs its request
		// table from its log and re-emits the cached reply without forwarding again.
		if result, ok := edge.results[request.ID]; ok && admitted {
			edge.mu.Unlock()
			if result.Error != "" {
				return reader.Result{}, errors.New(result.Error)
			}
			return result, nil
		}
		if !admitted {
			err = edge.party.Input("request", request)
			if err == nil {
				edge.admitted[request.ID] = string(encoded)
			}
		}
		edge.mu.Unlock()
		if err != nil && !errors.Is(err, dissy.ErrActionUnavailable) {
			return reader.Result{}, err
		}
		if failure := edge.party.Failure(); failure != nil {
			return reader.Result{}, failure
		}
		select {
		case <-ctx.Done():
			return reader.Result{}, ctx.Err()
		case <-changed:
		}
	}
}

// Head asks the reader actor for a ledger height and its ledger time. The actor obtains
// the height from replica reports.
func (edge *Backend) Head(ctx context.Context, nid, id string) (payment.Head, error) {
	if nid != edge.network.NID {
		return payment.Head{}, fmt.Errorf("unsupported network")
	}
	result, err := edge.exchange(ctx, reader.Request{ID: "head-" + id, Kind: "head"})
	if err != nil {
		return payment.Head{}, err
	}
	if result.Head == nil {
		return payment.Head{}, fmt.Errorf("reader did not produce a ledger head")
	}
	return *result.Head, nil
}

// Balance forwards an owner-authorized balance read at the signed height. The reader
// actor obtains matching replies before this method returns the view to the wallet.
func (edge *Backend) Balance(ctx context.Context, signed payment.SignedRead) (payment.BalanceView, error) {
	claim, err := payment.VerifyReadForNetwork(edge.network.NID, edge.network.ReaderID, signed)
	if err != nil {
		return payment.BalanceView{}, err
	}
	if claim.Operation != "balance" {
		return payment.BalanceView{}, fmt.Errorf("signature does not authorize a balance read")
	}
	result, err := edge.exchange(ctx, reader.Request{ID: readID("balance", signed), Kind: "balance", Read: &signed})
	if err != nil {
		return payment.BalanceView{}, err
	}
	if result.Balance == nil {
		return payment.BalanceView{}, fmt.Errorf("reader did not produce a balance")
	}
	return *result.Balance, nil
}

// Transactions forwards the owner’s signed request for the account history at a fixed
// height. The reader actor gathers the matching replicas’ answers.
func (edge *Backend) Transactions(ctx context.Context, signed payment.SignedRead) (payment.TransactionsView, error) {
	claim, err := payment.VerifyReadForNetwork(edge.network.NID, edge.network.ReaderID, signed)
	if err != nil {
		return payment.TransactionsView{}, err
	}
	if claim.Operation != "transactions" {
		return payment.TransactionsView{}, fmt.Errorf("signature does not authorize a transaction read")
	}
	result, err := edge.exchange(ctx, reader.Request{ID: readID("transactions", signed), Kind: "transactions", Read: &signed})
	if err != nil {
		return payment.TransactionsView{}, err
	}
	if result.Transactions == nil {
		return payment.TransactionsView{}, fmt.Errorf("reader did not produce transactions")
	}
	return *result.Transactions, nil
}

// Submit returns a queued receipt after the reader reports forwarding the signed
// payment to its channels. The wallet learns its settlement status through an account read.
func (edge *Backend) Submit(ctx context.Context, signed payment.SignedPayment) (wallet.Submission, error) {
	verified, err := payment.VerifyForNetwork(edge.network.NID, signed)
	if err != nil {
		return wallet.Submission{}, err
	}
	encoded, err := json.Marshal(signed)
	if err != nil {
		return wallet.Submission{}, err
	}
	digest := sha256.Sum256(encoded)
	result, err := edge.exchange(ctx, reader.Request{ID: "submit-" + hex.EncodeToString(digest[:]), Kind: "submit", Payment: &signed})
	if err != nil {
		return wallet.Submission{}, err
	}
	if !result.Queued {
		return wallet.Submission{}, fmt.Errorf("reader did not acknowledge forwarding")
	}
	return wallet.Submission{Transaction: verified.Transaction(), Status: "queued"}, nil
}

// Hash the entire authorized envelope: client-chosen request IDs are not global
// identities. This also prevents cached replies leaking across owners on restart.
func readID(kind string, signed payment.SignedRead) string {
	encoded, _ := json.Marshal(signed)
	digest := sha256.Sum256(encoded)
	return kind + "-" + hex.EncodeToString(digest[:])
}
