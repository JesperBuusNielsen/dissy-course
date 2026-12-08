// Command dissy-web starts the browser execution explorer with a selected
// teaching example loaded from the shared examples package.
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/games"
	"github.com/JesperBuusNielsen/dissy-course/internal/explorers"
)

func main() {
	address := flag.String("addr", "127.0.0.1:8080", "HTTP listen address")
	demo := flag.String("demo", "multisession", "example to load: multisession, fifo-messages, notfifo-messages, fifo-transactions (alias fifo), notfifo, bracha, badbracha, bracha-puzzle, bracha32, bracha33, arb, arb-corrupt, svup, svup-emulated, aba, aba-emulated, causal, causal-question-reply, causal-present, or causal-channels")
	activityPath := flag.String("game", "", "book activity YAML file (selects its example)")
	lecture := flag.Bool("lecture", false, "build the causal-present lecture diagram automatically, with one delivery every half second")
	flag.Parse()
	if *lecture && (*demo != "causal-present" || *activityPath != "") {
		log.Fatal("-lecture is only available with -demo causal-present, not with games or challenges")
	}

	var construct func() []*dissy.Party
	var game games.Game
	var err error
	viewID := *demo
	construct, err = explorers.Demo(*demo)
	if err != nil {
		log.Fatal(err)
	}
	if *activityPath != "" {
		var explicitDemo bool
		flag.Visit(func(option *flag.Flag) { explicitDemo = explicitDemo || option.Name == "demo" })
		if explicitDemo {
			log.Fatal("choose -demo or -game; a game selects its own example")
		}
		var err error
		construct, game, viewID, err = loadGame(*activityPath)
		if err != nil {
			log.Fatal(err)
		}
	}

	server, err := explorers.New(construct, game, explorers.InitialSetup(viewID))
	if err != nil {
		log.Fatal(err)
	}
	defer server.Close()
	server.SetViewDefaults(explorers.InitialView(viewID))
	if *lecture {
		if err := server.SetLecturePlayback(500 * time.Millisecond); err != nil {
			log.Fatal(err)
		}
	}
	fmt.Printf("DISSY Execution Explorer: http://%s\n", *address)
	if err := http.ListenAndServe(*address, server.Handler()); err != nil {
		// Fatal exits without running defers; release temporary logs first.
		if closeErr := server.Close(); closeErr != nil {
			log.Print(closeErr)
		}
		log.Fatal(err)
	}
}

// Activity IDs bind to ordinary Go assembly and checkers here, never to Go
// type names in a data file. The protocols and example constructors know
// nothing about the browser or whether a game is attached.
func loadGame(path string) (func() []*dissy.Party, games.Game, string, error) {
	activity, err := games.LoadActivity(path)
	if err != nil {
		return nil, nil, "", err
	}
	construct, game, err := explorers.Game(activity)
	return construct, game, activity.ID, err
}
