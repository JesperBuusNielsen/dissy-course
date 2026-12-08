# Replicated teaching bank

`Bank` runs above the Library binding `TOB`. The first implementation,
`tob.FourBracha`, uses P1, P2, P3, P4 and one ordinary Bracha4 broadcast per
proposer per phase. It waits for all four: agreement is preserved with at most
one Byzantine party, but a silent proposer can stop ordering forever. Reads
of already considered history remain available during that stall.

Run the complete in-memory example from the repository root:

```sh
go run ./examples/bank
go run ./examples/bank -tob three
```

The second command replaces only the `TOB` binding with `tob.ThreeBracha`,
using four ABA4 instances to select a common set of at least three proposal
broadcasts. It can progress with a silent fourth party. Both commands use the
same Bank, client scenario, and account engine. See
[the selection protocol](../tob/README.md) for retained proposals and liveness.

`examples.ConstructBankParties` prepares fresh Libraries and Parties. The
launcher attaches Transport and Scheduler. It generates ephemeral client keys
and signed payments before execution, then demonstrates payments waiting for
funding. Each replica returns the same historical balances. Restarting the
launcher creates a fresh example. Its factories retain the same scenario for
live Party crash/replay; fresh-process Restore would also need that scenario
supplied unchanged.

## Actor interface

Register `bank.Bank`, `tob.FourBracha` as `TOB`, and `bracha.Bracha4` in each
Library. Give the bank `Config{NID: bank.NetworkID}` on `config` before its first
activation. It creates the ordering child and prepares its receivers even when
the local replica has no transactions yet. The bank consumes the same ordered
records with any compatible `TOB` binding. The live example selects the
replica group when assembling that binding and the reader quorum logic.

| Stream | Input | Output |
| --- | --- | --- |
| `ingress` | `payment.SignedPayment` | None |
| `GetHeight` | `HeightRequest{RequestID}` | `HeightReply` with `Height` and `TimeUTC` |
| `GetBalance` | `BalanceRequest{RequestID, Height, Account}` | `BalanceReply` with `Balance` and `TimeUTC` |
| `GetTransactions` | `TransactionsRequest{RequestID, Height, Account}` | `TransactionsReply` with `Executed`, `Outstanding`, `TimedOut`, and `TimeUTC` |

These are repeated actor streams. Request IDs are nonempty strings chosen by
the parent and echoed for correlation. Account names are lowercase hexadecimal
SHA-256 hashes of public keys. Invalid reads are ignored. A request for height
greater than the current height stays pending until that height is reached;
it does not block other requests. Reads have no timeout. Height counts transaction
records delivered by TOB for consideration, starting at zero, including invalid,
duplicate, unfunded, and expired records. Executing or timing out an older
Outstanding payment does not advance height again.

Transaction reads include executed incoming and outgoing payments in execution
order, outstanding outgoing payments in ordering order, and timed-out outgoing
payments in timeout-height order (then original ordering within that height).
Each record retains
its original `TimeUTC` and ordering height; execution height and sequence number
support historical queries, but there is no execution timestamp. A payment
funded or timed out later still appears outstanding when reading an earlier
height. Timeout records include the height and ledger time which observed the
timeout. Balance and activity can both be read at the same chosen height.

## Ordering and ledger time

A phase begins when a replica has local ingress or receives another proposer's
current-phase Bracha output. It freezes its current list once, including an
empty list when necessary. Later ingress waits for the next phase. The proposal
contains that list and `Stamp = max(NowUTC(schedule), lastTime)`. NowUTC records
the local clock through Choice; recovery reuses the recorded value.

After all four outputs, TOB concatenates lists in P1, P2, P3, P4 order, preserving
order within each list. It chooses the second highest of the four stamps and
attaches that `TimeUTC` to every transaction emitted in the phase. It remembers
this time before preparing the next receivers. An empty phase emits no ledger
record. No new demand means no further proposals or empty-phase loop.

This is agreed ledger time derived from proposal clocks, not the physical
instant when ordering finishes. With at most one Byzantine party, the selected
time lies between honest proposal stamps and cannot decrease between phases.
Expiry compares signed deadlines with this agreed ledger time, not with the
receiver's current clock. It introduces no delivery timeout or clock-accuracy
assumption, and does not promise expiry at a particular physical instant.

The bank chapter's snippets treat ledger time as supplied data. Clock sampling
and aggregation live in `protocols/tob/ledger_time.go`, behind `makeProposal`
and `mergeProposals`, for explanation after Choice is introduced in SVUP/ABA.
Bracha submission, collection, the four-output condition, and transaction output
remain visible in the current listings.

`tob.Transaction` embeds the signed envelope and adds TOB-owned `TimeUTC`.
There are no separator records or end markers. Client ingress and Byzantine
proposal records supplying `timeUTC` are discarded, including null. Obsolete
`endPhase` fields are rejected too. A malformed batch counts as an empty batch
stamped with the previous ledger time; malformed individual records are
discarded without reordering others. Bracha carries the entire proposal as
opaque JSON, without a second JSON layer inside a string.

## Shared account engine

The replicated Bank and standalone dummy wallet edge both use `payment.State`.
The dummy directly supplies a verified transaction and its local ordering time;
the replicated version takes the transaction and time from TOB. CSAUDUMB and
CSAUMAIN remain separate networks. Both retain unfunded payments and use the
same settlement, deduplication, balance, and historical-activity rules.

The wallet signs its original JSON bytes, carrying them as a byte payload
(encoded as base64 in the outer JSON) with its signature and public key. The
bank verifies those bytes and then decodes the authenticated instruction. Its
ingress check forwards the original envelope unchanged. It verifies again
after TOB, since a corrupt proposer can bypass honest ingress. Once in validated
account state, a transaction needs no further signature check. Comments allow
up to 280 Unicode code points and are part of the signature; there is no padding,
so message lengths leak information.

Invalid records have no payment effect but still count toward height. The engine
remembers and deduplicates all decoded signed fields together: NID, sender,
receiver, amount, nonce, comment, and `ValidUntil` normalized to UTC. Signature
bytes and JSON spelling are not part of identity. An unfunded or timed-out payment
is already remembered, so resubmitting it cannot create another copy or revive it.

Each signed payment requires a `validUntil` timestamp. The wallet defaults to
phone time plus one minute when signing; a retry keeps that original deadline.
Verification authenticates the deadline without consulting a clock. For each
new ordered record at ledger time T, first move every Outstanding payment with
`ValidUntil < T` to TimedOut. A new payment already expired at T goes directly
there, even if funded. Equality is still valid. The entire ensuing settlement
cascade uses T. Invalid and duplicate ordered records also advance ledger time
and trigger expiry; dummy retries of already accepted payments do not order a
new record. Idle time and reads never expire a payment.

For each new record, settlement repeatedly executes the **globally oldest
currently funded** outstanding payment. Per-account indexes discover candidates
when money arrives; a single priority queue preserves their global ordering.
Funds are rechecked when a candidate is selected, since an earlier execution
may have spent the same account's balance. Each executed payment is removed,
so the cascade is finite. The cascade completes before exposing this height
or considering the next ordered record, independent of activation grouping.

Every account starts with 100. A funded self-payment executes without changing
balances; an unfunded self-payment stays outstanding. Per-account histories
record the final balance at each height where it changes. For example,
`[A->B:150, C->A:100, A->D:100]` gives A balances 100, 50, 50 at heights 1, 2, 3.
The older A->B executes immediately after C->A funds it; A->D then waits.
Later funding does not rewrite those historical answers.

Returned balances are detached `big.Int` values, avoiding an aggregate balance
cap; individual signed amounts retain the wallet's format and range. Returned
transaction histories are detached too. Party outputs still require persistence
where Persist is attached.

## Running the bank

The in-memory example starts with fresh balances on each run. The deployed bank
uses ordinary DISSY Party persistence and replay, including the recorded
proposal-clock choices.

The wallet accesses the replicated bank through a registered reader. Its HTTP
adapter submits requests through `Party.Input` and waits for persisted replies.
The reader actor performs the quorum checks. [Registered bank readers](../reader/README.md)
