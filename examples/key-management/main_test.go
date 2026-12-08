package main

import (
	"bytes"
	"testing"

	"github.com/JesperBuusNielsen/dissy-course/minica"
)

func TestKeyManagementExample(t *testing.T) {
	var output bytes.Buffer
	if err := run(&output); err != nil {
		t.Fatal(err)
	}
	if output.String() != "P1 and P2 verified each other's CA-issued certificates.\n" {
		t.Fatal(output.String())
	}
}

func TestCertificateDoesNotAuthorizeAnotherParty(t *testing.T) {
	ca, err := minica.New()
	if err != nil {
		t.Fatal(err)
	}
	credentials, err := partyCredentials(ca, "P1")
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"P2", "p1"} {
		if err := verifyCertificate(ca.Certificate, credentials.Certificate, expected); err == nil {
			t.Fatalf("P1 certificate authorized %s", expected)
		}
	}
}
