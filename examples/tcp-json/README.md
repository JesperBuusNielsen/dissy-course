# TCP and JSON

This standalone introduction uses Go's standard library to exchange one ATM
withdrawal request and reply over TCP.

From the repository root, start the server:

```sh
go run ./examples/tcp-json/server
```

Wait for its `ATM server listening on 127.0.0.1:18081` log, then run the client in
a second terminal, also from the repository root:

```sh
go run ./examples/tcp-json/client
```

The client requests a withdrawal of 70 from Alice's initial balance of 100 and
prints:

```text
request withdrawal-001: accepted=true, balance=30, reason=""
```

The server handles one request, sends its reply, and exits. The client exits
after printing the reply. Start the server again to repeat the exchange.
