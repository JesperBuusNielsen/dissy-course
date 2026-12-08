# Total-order broadcast

Both `FourBracha` and `ThreeBracha` implement the Bank's `TOB` Library slot.
They take an initial `start` input and a stream of signed payments on `ingress`,
and produce ordered transactions on `egress`. They use fixed parties P1–P4,
ordinary opaque Bracha4 proposals, and the same validation and ledger-time
helpers. Neither emits separators. Bank and the shared payment engine do not
depend on which ordering implementation is registered.

`FourBracha` waits for all four proposals in each phase. It is deliberately
simple and loses liveness when one proposer withholds. The original book
listings and default `go run ./examples/bank` use this version.

## Selecting at least three proposals

`ThreeBracha` uses four instances of ABA4 per selection round, one for each
sender. Register Bracha4, ABA4, and SVUP4 alongside it. Run the same bank with:

```sh
go run ./examples/bank -tob three
```

1. Give an ABA input 1 once its proposal's Bracha output is available.
2. Once three ABAs have decided 1, give 0 to every remaining unvoted ABA.
3. Wait for all four decisions and every proposal selected by a decision of 1.
4. Concatenate all selected lists in P1–P4 order, preserving list order.

The core can contain three or four proposals. A local 0 input can still
lead to a decision of 1, so step 3 must wait for its proposal too. Available
proposals receive 1 before considering the 0 fallback. Malformed
proposal outputs count as available; deterministic validation interprets them
as empty, using the previous ledger time as their stamp.

## Held proposals and idle execution

There are two counters: a common selection round and a generation for each
sender's proposal. Only selected senders advance their proposal generations.
An unselected sender keeps the same Bracha instance, list, and timestamp for
the next selection. New local payments stay queued behind that frozen prefix.

This retention matters for liveness. Replacing an excluded proposal each round
would let an asynchronous schedule keep excluding the same honest sender while
eventually delivering every abandoned proposal. A retained honest proposal
eventually reaches all honest parties. If selections continue, a later fresh
ABA then receives 1 from all honest parties and selects it.

A nonempty held proposal can itself wake the next selection on arrival. Empty
held proposals alone do not trigger more rounds: selecting three could keep
leaving another empty proposal behind forever. When new local work is queued
behind such an empty head, a round-specific wake message starts the selection
at the other parties too. Each party relays it once when becoming active, so a
selective corrupt wake cannot leave one honest party working alone. No timer,
failure detector, or bound on the number of selection rounds is used.

Keep completed proposal and ABA children: local completion does not mean slow
peers have received their READY messages. The selector does not retire them.
ABA's internal, proven termination gadget still retires its inner phases.

## Ledger time and recovery

A new local proposal samples recorded `NowUTC` once, using its candidate ID,
and clamps the stamp to the previous ledger time. Held proposals do not sample
again. The selected core's second highest stamp (its median when there are
three) is clamped to the previous ledger time before it is attached to every
emitted transaction. Old held stamps therefore cannot move ledger time back.
With at most one Byzantine party, the second highest stamp lies within the
honest selected proposal-stamp range; the final clamp may retain a later time
already agreed in an earlier selection. This is not a freshness guarantee.

Ordinary actor history reconstructs candidate generations, pending lists,
votes, decisions, and recorded clock choices. Tests cover a partial selection
across crash/replay, scripted late arrivals and held empty proposals, and real
Bracha/ABA runs with a completely silent fourth party. These finite tests
exercise the implementation; the liveness argument also uses fair honest
execution/delivery and ABA's probabilistic termination assumptions.

Book regions: `ThreeBrachaStruct`, `ThreeBracha`, `ThreeBrachaCore`, and
`ThreeBrachaAdvance`. Clock sampling and timestamp aggregation remain outside
the original bank chapter's snippets.
