// Command dissy-crash-agent controls a fixed set of DISSY systemd workers.
// It is an independent, mutually authenticated administrative service.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	"github.com/JesperBuusNielsen/dissy-course/internal/crashcontrol"
)

func main() {
	configFile := flag.String("config", "", "root-owned control configuration")
	check := flag.Bool("check", false, "validate configuration and credentials without listening")
	flag.Parse()
	if err := run(*configFile, *check); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run checks the host’s configuration and control credentials, then starts the agent
// that supervises the configured local services.
func run(filename string, check bool) error {
	if flag.NArg() != 0 || filename == "" {
		return fmt.Errorf("use -config /absolute/path/agent.json")
	}
	config, err := crashcontrol.ReadConfig(filename)
	if err != nil {
		return err
	}
	if _, err := config.TLSConfig(); err != nil {
		return err
	}
	if check {
		return nil
	}
	if runtime.GOOS != "linux" {
		return fmt.Errorf("crash supervision requires Linux and systemd")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return crashcontrol.Serve(ctx, config)
}
