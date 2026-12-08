// Command dissy-wallet starts a disposable payment edge and local wallet.
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"

	"github.com/JesperBuusNielsen/dissy-course/payment"
	"github.com/JesperBuusNielsen/dissy-course/wallet"
)

func main() {
	address := flag.String("addr", "127.0.0.1:8085", "HTTP listen address")
	edgeURL := flag.String("edge", "", "initial edge URL; empty uses the wallet's own origin")
	export := flag.String("export", "", "export static wallet to this directory instead of serving; requires -edge https://...")
	flag.Parse()
	if flag.NArg() != 0 {
		log.Fatal("unexpected arguments")
	}
	if *export != "" {
		if err := wallet.Export(*export, *edgeURL); err != nil {
			log.Fatal(err)
		}
		return
	}
	fmt.Printf("DISSY Wallet: http://%s\n", *address)
	fmt.Printf("Practice network %s. Every new account starts with 100. Restart resets all balances and nonces.\n", payment.NetworkID)
	// This is the explicitly disposable teaching edge, not a DISSY deployment.
	// No delivery deadline, implicit retry, actor, or persistence is introduced.
	server := &http.Server{Addr: *address, Handler: wallet.Handler(wallet.NewDummy(), *edgeURL)}
	log.Fatal(server.ListenAndServe())
}
