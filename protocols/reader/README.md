# Registered bank readers

`ReaderClient` is the reader quorum logic (RQL); `ReaderServer` is its bank-side
endpoint. Both run at `/base/bank/<ReaderID>`. Their buffered channels give each
request a distinct transport MID. The HTTP server only injects root requests and
waits for persisted root replies. `examples/reader.go` assembles the two roles.

A head read asks P1–P4 for their heights, takes the second highest of the first
three distinct replies, then asks all four for ledger time at that exact height.
It accepts two matching replies from distinct replicas. Account reads likewise
accept two matching values at their signed height. With at most one Byzantine
bank server, an accepted answer therefore agrees with an honest replica's
immutable historical state. Future-height reads remain pending independently;
no timeout is used to declare a replica failed or abandon a protocol request.

The seven-server project uses P1–P7 and tolerates two Byzantine replicas.
The reader takes the third-highest of five distinct height reports and accepts
three matching replies at that height. The signed requests and HTTP endpoints
are identical for either bank.

The wallet owner signs the original JSON bytes containing `nid`, `account`,
`readerID`, `requestID`, `operation`, and `height`. Each bank-side endpoint
checks this signature against its configured, authenticated reader peer.
Reader registration is not permission to read every account. Replaying an
authorization permits only that same historical read; it does not authorize a
new height or a different reader. Height and ledger-time discovery are public.

The chosen RQL sees account data and is trusted to report the quorum correctly.
HTTPS protects wallet–RQL traffic; authenticated QUIC/TLS protects RQL–bank
traffic. There is no application ciphertext or bank-signed proof to the wallet.
Dynamic readers and end-to-end privacy remain advanced projects.

Submission records forwarding to every configured bank server, then produces a queued
acknowledgement. Persistence gates that acknowledgement, so a process restart
can reconstruct the forwarding work. It does not imply ordering or execution.
An exact same request retry uses the cached result. Forwarding one payment to
several replicas can create several ordered records, but the shared bank engine
executes the payment only once. Its height still counts every ordered record.

The HTTP adapter hashes complete signed requests for correlation: a caller's
chosen request ID is not a globally unique identity or an authorization token.
Canceling an HTTP wait leaves already-admitted protocol work intact. Each QUIC
process restart constructs a new adapter after restoring the Party. A test that
explicitly crashes an INMEM Party must similarly rebuild its external adapter;
the browser's INMEM crash controls are not exposed by the wallet server.

Histories and completed request tables are retained. There is no paging or
collection in this slice. The existing outgoing QUIC frame limit is still fatal
when exceeded, including by a very large transaction-history reply; data is
never silently truncated.
