# DISSY course framework

**Spring 2027 preview · Work in progress.** This is the student edition of the Go framework for *Distributed Systems and Security*. Examples and exercises may change before the course starts.

## Run your first example

You need Git and Go 1.27 or later. Run these commands in a terminal.

```sh
git clone https://github.com/JesperBuusNielsen/dissy-course.git
cd dissy-course
go version
go run ./examples/fifo
```

Go downloads the dependencies on the first run. Two parties then run on your machine using an in-memory transport. The sender submits four transactions, and the receiving application checks their order. A successful run prints this line.

```text
P2 received all 4 transactions in order.
```

Build the packages and run the core framework tests from the same directory.

```sh
go build ./...
go test .
```

## Try it in the browser

Run `go run ./interactions/fifo` and open the local address it prints. This version uses four short messages so you can follow them on the timelines. With **Auto step** off, step the actors until you can deliver the first message. Deliver it, then step the receiving actor to see when it produces output. Keep the terminal open while you experiment. Press Ctrl+C there to stop the interaction.

## Find your way through the code

- Start with the two-party application to see what the sender supplies and what the receiver checks. [FIFO application](examples/fifo.go)
- Follow the application's FIFO child to see how its `Activate` method reads inputs, sends messages, opens listens and gives output back to its parent. [FIFO protocol](protocols/fifo/fifo.go)
- See how the launcher connects the parties to a transport and lets the scheduler run them. [FIFO launcher](examples/fifo/main.go)

From the repository root, `go doc .` introduces the framework. For a single operation, try `go doc Party.Receive` and then `go doc Party.Step`. These explain the two actions you can take separately in the browser.

If you write your own example in a new folder, import the framework as `dissy "github.com/JesperBuusNielsen/dissy-course"`, just as the FIFO launcher does.

## Work on an exercise

The ordinary FIFO example above is complete. Programming exercises include starter methods for you to fill in and tests to check your implementation. For example, run the windowed FIFO receiver tests with this command.

```sh
go test ./protocols/fifo -run WindowedFIFO -v
```

Those exercise tests are expected to fail on a fresh checkout. Run them again as you implement the receiver. [Windowed FIFO starter](protocols/fifo/windowed.go) · [Windowed FIFO tests](protocols/fifo/windowed_test.go)

## License

The framework code is distributed under the MIT License. You can use, modify and share it, including commercially, with the copyright and license notice. Bundled third-party software carries its own notices. [MIT License](LICENSE) · [Bundled wallet software notices](wallet/static/vendor/hash-wasm-4.12.0/THIRD-PARTY-NOTICES.md)
