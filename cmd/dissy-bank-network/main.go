// Command dissy-bank-network runs four bank replicas and one reader as separate
// localhost QUIC processes, with an ordinary wallet HTTP interface at the edge.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"syscall"
)

func main() {
	directory := flag.String("dir", "", "configuration and logs directory; default creates a retained temporary directory")
	httpAddress := flag.String("http", "127.0.0.1:8086", "initial reader HTTP listen address (loopback only)")
	udpBase := flag.Int("udp-base", 9101, "initial first localhost UDP port; uses five consecutive ports")
	config := flag.String("config", "", "run one independent Party using this worker JSON configuration")
	checkConfig := flag.String("check-config", "", "validate a worker's identity/configuration without opening sockets or touching its state")
	parentPipe := flag.Bool("parent-pipe", false, "internal: stop a worker when its coordinator closes stdin")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	if flag.NArg() != 0 {
		err = fmt.Errorf("unexpected positional arguments")
	} else if *parentPipe && (*config == "" || *checkConfig != "") {
		err = fmt.Errorf("-parent-pipe requires -config")
	} else if *checkConfig != "" {
		err = checkWorker(*checkConfig)
	} else if *config != "" {
		if *parentPipe {
			var cancel context.CancelFunc
			ctx, cancel = coordinatorContext(ctx, os.Stdin)
			defer cancel()
		}
		err = runWorker(ctx, *config)
	} else {
		err = runNetwork(ctx, *directory, *httpAddress, *udpBase)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// Only coordinator-launched workers watch stdin. Independent workers retain
// ordinary terminal signal handling; their stdin is not a lifetime signal.
func coordinatorContext(parent context.Context, input io.Reader) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	go func() {
		_, _ = io.Copy(io.Discard, input)
		cancel()
	}()
	return ctx, cancel
}

// warnTeachingKeys describes the protection the operator can expect for the teaching
// bank’s private key files on this operating system.
func warnTeachingKeys(output io.Writer) {
	fmt.Fprintln(output, "WARNING: Teaching bank only. Private keys are stored unencrypted on disk, not protected by hardware. Do not use real keys or money.")
	if runtime.GOOS == "windows" {
		fmt.Fprintln(output, "WARNING: Windows key-file access uses the containing directory's ACLs; Unix 0600 permissions are not enforced.")
	}
}
