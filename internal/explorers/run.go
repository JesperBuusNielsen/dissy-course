package explorers

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"time"

	"github.com/JesperBuusNielsen/dissy-course/games"
	"github.com/JesperBuusNielsen/dissy-course/webui"
)

// Options belongs to a browser launcher, not to the protocol it displays.
// A copied interaction can supply its own constructor, view and pure checker.
type Options struct {
	// Initial visibility and layout of the timeline controls.
	View *webui.ViewDefaults
	// Optional initial scheduling actions, performed again on reset.
	Setup webui.ExecutionSetup
	// Observes the run to report milestones and completion to students.
	Game    games.Game
	Lecture bool // The dedicated causal-present lecture animation only.
}

// Main starts an ordinary standalone interaction. The constructor is explicit:
// adding an interactions/<name>/main.go needs no central name registration.
func Main(construct Construct, options ...Options) {
	if len(options) > 1 {
		fmt.Fprintln(os.Stderr, "interaction accepts at most one Options value")
		os.Exit(1)
	}
	var settings Options
	if len(options) == 1 {
		settings = options[0]
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, construct, settings); err != nil {
		fmt.Fprintln(os.Stderr, "Interaction failed:", err)
		os.Exit(1)
	}
}

// run binds the local interaction’s HTTP listener, builds its initial execution, and
// serves the browser until shutdown. The displayed browser URL may be the forwarded
// address on the student’s host.
func run(ctx context.Context, args []string, output io.Writer, construct Construct, options Options) (result error) {
	flags := flag.NewFlagSet("interaction", flag.ContinueOnError)
	flags.SetOutput(output)
	address := flags.String("addr", "127.0.0.1:8080", "HTTP listen address")
	browserURL := flags.String("browser-url", "", "address to display when a VM forwards a different browser port")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q; use -help for options", flags.Arg(0))
	}
	if *browserURL != "" {
		parsed, err := url.Parse(*browserURL)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil {
			return fmt.Errorf("browser-url must be an absolute HTTP or HTTPS address")
		}
	}
	if construct == nil {
		return errors.New("interaction needs a party constructor")
	}

	// Bind before constructing an execution or announcing success. A busy port
	// must not look like a running interaction, or create disposable histories.
	listener, err := net.Listen("tcp", *address)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", *address, err)
	}
	defer listener.Close()
	server, err := New(construct, options.Game, options.Setup)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, server.Close()) }()
	server.SetViewDefaults(options.View)
	if options.Lecture {
		if err := server.SetLecturePlayback(500 * time.Millisecond); err != nil {
			return err
		}
	}
	if *browserURL == "" {
		*browserURL = "http://" + listener.Addr().String()
	}
	httpServer := &http.Server{Handler: server.Handler()}
	finished := make(chan error, 1)
	go func() {
		finished <- httpServer.Serve(listener)
	}()
	fmt.Fprintf(output, "Interaction ready. Open %s in your browser.\nKeep this terminal open. Ctrl+C stops this run.\n", *browserURL)
	select {
	case err = <-finished:
		return err
	case <-ctx.Done():
		// This stops the local explorer, not a protocol peer or network
		// obligation. Finish admitted handlers before removing temporary logs.
		if err := httpServer.Shutdown(context.Background()); err != nil {
			return err
		}
		err = <-finished
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// LocalPractice keeps executable checks usable without the book's activity
// files. Full course instructions remain in the book-owned catalogue.
func LocalPractice(title string, check games.Check, progress ...func(games.View) []games.Milestone) games.Game {
	activity := games.Activity{Instruction: "Local practice: " + title + ". Use the exercise instructions supplied for your class."}
	if len(progress) == 1 {
		return activity.WithProgress(check, progress[0])
	}
	if len(progress) != 0 {
		panic("local practice accepts at most one progress function")
	}
	return activity.WithCheck(check)
}
