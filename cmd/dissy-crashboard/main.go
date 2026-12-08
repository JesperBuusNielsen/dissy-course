// dissy-crashboard serves the public experiment board behind an HTTPS proxy.
// Its dedicated mTLS credential authorizes only the configured control agents.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/JesperBuusNielsen/dissy-course/internal/crashboard"
	"golang.org/x/crypto/bcrypt"
)

func main() {
	filename := flag.String("config", "", "Private board configuration JSON")
	hash := flag.Bool("hash-password", false, "Read one password line from stdin and print only its bcrypt hash")
	check := flag.Bool("check", false, "Validate configuration and TLS credentials without listening or contacting agents")
	flag.Parse()
	if err := run(*filename, *hash, *check); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run starts the board behind its HTTPS proxy. Its other command-line modes prepare a
// password hash or validate the service configuration.
func run(filename string, hash, check bool) error {
	if hash && check {
		return errors.New("choose -hash-password or -check")
	}
	if hash {
		password, err := bufio.NewReader(io.LimitReader(os.Stdin, 128)).ReadString('\n')
		if err != nil && err != io.EOF {
			return err
		}
		password = strings.TrimSuffix(strings.TrimSuffix(password, "\n"), "\r")
		if len(password) < 8 || len(password) > 72 {
			return errors.New("use a password between 8 and 72 bytes")
		}
		encoded, err := bcrypt.GenerateFromPassword([]byte(password), 12)
		if err != nil {
			return err
		}
		fmt.Println(string(encoded))
		return nil
	}
	file, err := os.Open(filename)
	if err != nil {
		return err
	}
	defer file.Close()
	var config crashboard.Config
	decoder := json.NewDecoder(io.LimitReader(file, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("expected one configuration object")
	}
	host, _, err := net.SplitHostPort(config.ListenAddress)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		return errors.New("listenAddress must be a loopback IP and port; publish through HTTPS")
	}
	handler, err := crashboard.New(config)
	if err != nil {
		return err
	}
	if check {
		fmt.Println("Crash-board configuration and TLS credentials checked.")
		return nil
	}
	server := &http.Server{Addr: config.ListenAddress, Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second, WriteTimeout: 25 * time.Second, IdleTimeout: 60 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() { <-ctx.Done(); _ = server.Close() }()
	err = server.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
