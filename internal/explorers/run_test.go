package explorers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/examples"
	"github.com/JesperBuusNielsen/dissy-course/games"
	"github.com/JesperBuusNielsen/dissy-course/webui"
)

// A channel keeps the assertion independent of the server's printing goroutine.
type readyOutput chan string

func (output readyOutput) Write(data []byte) (int, error) {
	output <- string(data)
	return len(data), nil
}

func startForTest(t *testing.T, arguments []string, options Options) (string, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	output := make(readyOutput, 10)
	finished := make(chan error, 1)
	go func() { finished <- run(ctx, arguments, output, examples.ConstructFIFOMessageParties, options) }()
	stop := func() {
		cancel()
		select {
		case err := <-finished:
			if err != nil {
				t.Errorf("stop interaction: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("interaction did not stop")
		}
	}
	t.Cleanup(cancel)
	select {
	case text := <-output:
		return text, stop
	case err := <-finished:
		t.Fatalf("interaction failed before ready: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("interaction did not become ready")
	}
	return "", stop
}

func TestInteractionServesLocalAssetsAndRetainsGameAndView(t *testing.T) {
	text, stop := startForTest(t, []string{"-addr", "127.0.0.1:0"}, Options{
		Game: LocalPractice("four messages", games.NotFIFO2143()),
		View: &webui.ViewDefaults{ShowBase: true, GlobalTime: true},
	})
	var address string
	if _, err := fmt.Sscanf(text, "Interaction ready. Open %s in your browser.", &address); err != nil {
		stop()
		t.Fatalf("missing browser address: %q", text)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	response, err := client.Get(address + "/api/snapshot")
	if err != nil {
		stop()
		t.Fatal(err)
	}
	var snapshot webui.Snapshot
	err = json.NewDecoder(response.Body).Decode(&snapshot)
	response.Body.Close()
	if err != nil || snapshot.Game == nil || !strings.Contains(snapshot.Game.Explanation, "four messages") ||
		snapshot.ViewDefaults == nil || !snapshot.ViewDefaults.ShowBase || !snapshot.ViewDefaults.GlobalTime {
		stop()
		t.Fatalf("local options lost: %+v; %v", snapshot, err)
	}
	response, err = client.Get(address + "/")
	if err != nil {
		stop()
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Errorf("embedded browser assets returned %s", response.Status)
	}
	stop()
	listener, err := net.Listen("tcp", strings.TrimPrefix(address, "http://"))
	if err != nil {
		t.Fatalf("stopped interaction retained its listener: %v", err)
	}
	listener.Close()
}

func TestInteractionDisplaysOnlyForwardedBrowserURL(t *testing.T) {
	text, stop := startForTest(t, []string{"-addr", "127.0.0.1:0", "-browser-url", "http://127.0.0.1:18080"}, Options{})
	defer stop()
	if !strings.Contains(text, "http://127.0.0.1:18080") || strings.Count(text, "http://") != 1 {
		t.Fatalf("ambiguous browser address: %q", text)
	}
}

func TestBusyPortDoesNotConstructOrAnnounceInteraction(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	constructed := false
	var output bytes.Buffer
	err = run(context.Background(), []string{"-addr", listener.Addr().String()}, &output, func() []*dissy.Party {
		constructed = true
		return examples.ConstructFIFOMessageParties()
	}, Options{})
	if err == nil || constructed || strings.Contains(output.String(), "ready") {
		t.Fatalf("busy port accepted: constructed=%v, output=%q, err=%v", constructed, &output, err)
	}
}

func TestHelpAndInvalidOptionsNeverConstructAnInteraction(t *testing.T) {
	for _, arguments := range [][]string{{"-help"}, {"extra"}, {"-browser-url", "8080"}, {"-browser-url", "file:///tmp/file"}} {
		constructed := false
		var output bytes.Buffer
		err := run(context.Background(), arguments, &output, func() []*dissy.Party {
			constructed = true
			return examples.ConstructFIFOMessageParties()
		}, Options{})
		if constructed || (arguments[0] == "-help") != (err == nil) {
			t.Fatalf("options %q: constructed=%v, err=%v", arguments, constructed, err)
		}
	}
}
