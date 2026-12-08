// Command bank-bench measures four independent localhost QUIC bank processes.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	rounds := flag.Int("rounds", 10, "batches per server")
	group := flag.Int("group-size", 100, "accounts and payments per batch per server")
	out := flag.String("out", "", "new result directory (default: temporary directory)")
	worker := flag.String("worker", "", "internal worker party name")
	flag.Parse()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	var err error
	if *worker != "" {
		err = runWorker(ctx, *worker)
	} else if flag.NArg() != 0 || *rounds < 1 || *group < 1 {
		err = fmt.Errorf("expected positive -rounds and -group-size, with no positional arguments")
	} else {
		err = runBenchmark(ctx, *rounds, *group, *out)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
