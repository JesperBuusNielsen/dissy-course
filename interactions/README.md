# Browser interactions

Each subfolder is an ordinary Go program. Its `main.go` selects the parties and
calls the shared browser launcher. The folder name selects the program; there
is no list of names to edit when you add your own.

From the framework directory on macOS, Linux or native Windows:

```sh
go run ./interactions/fifo
```

Wait for `Interaction ready`, then open the address it prints (normally
<http://127.0.0.1:8080>). Keep the terminal running. Press Ctrl+C to stop, save
your changes, and repeat the command to compile and start a fresh interaction.
Refresh the browser after restarting.

With the Windows course VM package, run this in **Windows PowerShell** from
the extracted folder containing `DISSY.cmd`:

```powershell
.\DISSY.cmd explorer fifo
```

The launcher compiles and runs the named folder inside Ubuntu and forwards its
web server to <http://127.0.0.1:18080> on Windows. It prints that Windows address,
so you need not translate between the guest and host ports. Plain `explorer`
starts `fifo`; `explorer --list` lists the folders present in the VM.

## Examples to try

| Folders | What they show |
| --- | --- |
| `fifo`, `notfifo` | Four short messages, with and without FIFO ordering |
| `fifo-transactions`, `notfifo-transactions` | The transaction-valued book examples |
| `fifo-windowed` | The hundred-message windowed FIFO exercise |
| `multisession` | Parties, actors and sessions |
| `reply-before-question`, `notfifo2143` | Ordering activities with local completion checks |
| `bracha`, `badbracha`, `bracha-puzzle`, `bracha32`, `bracha33`, `bracha7` | Reliable broadcast and its variants |
| `bracha4-complete`, `bracha33-liveness`, `badbracha4-liveness`, `bracha32-agreement` | The four Bracha activities, with local checks |
| `arb`, `arb-corrupt` | Reliable-broadcast emulation |
| `svup`, `svup-emulated`, `aba`, `aba-emulated` | Agreement, with protocol or emulated broadcasts |
| `causal`, `causal-channels` | Causal delivery with emulated or explicit channels |
| `causal-question-reply`, `causal-target-clock` | Causality activities with milestones |
| `causal-queue-deadlock`, `causal-forgotten-sends`, `causal-hidden-dependency` | Deliberately faulty causal-delivery variants |
| `causal-present` | The automatically built lecture diagram |

Local practice keeps the activity's checker and milestones where applicable.
The detailed instructions remain in the course material. These standalone runs
do not issue challenge certificates or change the public learning catalogue.

## Add your own

For example, copy `interactions/fifo` to `interactions/my-experiment`. On native
Windows this can be done in File Explorer or with:

```powershell
Copy-Item -Recurse interactions/fifo interactions/my-experiment
```

On macOS, Linux, or in the VS Code terminal connected to Ubuntu:

```sh
cp -R interactions/fifo interactions/my-experiment
```

Open the copied `main.go`. Its essential call is:

```go
explorers.Main(examples.ConstructFIFOMessageParties)
```

Replace the constructor with your own function returning `[]*dissy.Party`.
That function may live in another Go file in the same folder. The common helper
attaches an interactive scheduler and in-memory transport, serves the local web
interface, and supports reset and the existing crash/recovery controls. See
`bracha/main.go` for initial view settings and `causal-question-reply/main.go`
for attaching a pure completion checker. Protocol code stays independent of the
browser interface.

Then run `go run ./interactions/my-experiment` directly, or
`.\DISSY.cmd explorer my-experiment` from Windows for the course VM. A folder
name starts with an ASCII letter or digit and then uses ASCII letters, digits,
hyphens or underscores. The Windows helper only runs
folders below the VM checkout's `interactions` directory.

All browser assets are included in the framework. Initial installation downloads
the Go dependencies; those supplied interactions can then run without Internet.
If your own program adds an external Go dependency, download it while online
before using that program offline. The separate offline quiz package is still
planned.

## Launcher options

`go run ./interactions/fifo -help` lists the shared options. `-addr` selects the
listen address. The VM helper supplies `-browser-url` to display the forwarded
Windows address; this changes only the printed URL, not the listener or protocol.
The default listener is local to the machine running Go.
