// Command snowblind runs the three-message blind-signing exchange locally.
// The separate roles share a process only to keep this example easy to run.
package main

// DISSYF NAMEDPATH SNOWBLINDDEMO

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/JesperBuusNielsen/dissy-course/snowblind"
)

// run plays both sides of the example exchange and checks the resulting
// signature.
func run(output io.Writer) error {
	key := snowblind.GenerateKey()
	publicKey := key.Public() // The user and verifier need an authentic copy.
	message := []byte("An anonymous statement chosen by the user")

	commitment, signer, err := key.Begin()
	if err != nil {
		return err
	}
	// Signer -> user: commitment. The message stays with the user.
	challenge, user, err := snowblind.Blind(publicKey, message, commitment)
	if err != nil {
		return err
	}
	// User -> signer: only the blinded challenge.
	response, err := signer.Respond(challenge)
	if err != nil {
		return err
	}
	// Signer -> user: response. The user checks and unblinds it locally.
	signature, err := user.Unblind(response)
	if err != nil {
		return err
	}
	if !snowblind.Verify(publicKey, message, signature) {
		return fmt.Errorf("the final signature did not verify")
	}
	// A verifier needs no signing-session identifier or transcript.
	if err := json.NewEncoder(output).Encode(struct {
		Suite     string              `json:"suite"`
		PublicKey snowblind.PublicKey `json:"publicKey"`
		Message   string              `json:"message"`
		Signature snowblind.Signature `json:"signature"`
	}{snowblind.Suite, publicKey, string(message), signature}); err != nil {
		return err
	}
	_, err = fmt.Fprintf(output, "Blind signature verified (%d bytes before JSON encoding).\n", snowblind.SignatureSize)
	return err
}

func main() {
	if err := run(os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
