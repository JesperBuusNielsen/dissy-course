// Command key-management illustrates local key generation and CA certification.
// It keeps all roles in one process, without writing any private keys to disk.
package main

// DISSYF NAMEDPATH KEYMANAGEMENTDEMO
// DISSYF NAMEDPATH WALLETPINWARMUP examples/key-management/wallet-pin-warmup.json
// DISSYF NAMEDPATH WALLETPINEXAMPLE examples/key-management/wallet-pin.json

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"os"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/minica"
)

// partyCredentials generates the party's private key locally and asks the
// teaching CA to certify its public key for the given name.
// DISSYF SNIPPET MiniCACredentials BEGIN
func partyCredentials(ca *minica.CA, name string) (dissy.TLSCredentials, error) {
	key, err := minica.GenerateKey()
	if err != nil {
		return dissy.TLSCredentials{}, err
	}
	certificate, err := ca.Issue(name, &key.PublicKey)
	if err != nil {
		return dissy.TLSCredentials{}, err
	}
	return dissy.TLSCredentials{
		Certificate: tls.Certificate{
			Certificate: [][]byte{certificate.Raw},
			PrivateKey:  key,
		},
		TrustedCA: ca.Certificate,
	}, nil
}

// DISSYF SNIPPET MiniCACredentials END

// run sets up two parties and checks their certificates against the example's
// provisioned root.
func run(output io.Writer) error {
	ca, err := minica.New()
	if err != nil {
		return err
	}
	party1, err := partyCredentials(ca, "P1")
	if err != nil {
		return err
	}
	party2, err := partyCredentials(ca, "P2")
	if err != nil {
		return err
	}
	// A peer supplies its public certificate. The verifier already has the CA
	// trust anchor; it need not have a stored certificate for every other party.
	if err := verifyCertificate(party1.TrustedCA, party2.Certificate, "P2"); err != nil {
		return err
	}
	if err := verifyCertificate(party2.TrustedCA, party1.Certificate, "P1"); err != nil {
		return err
	}
	_, err = fmt.Fprintln(output, "P1 and P2 verified each other's CA-issued certificates.")
	return err
}

// Certificate verification alone does not prove possession of the private key.
// The following chapter's TLS handshake supplies that proof.
func verifyCertificate(ca *x509.Certificate, identity tls.Certificate, expected string) error {
	certificate, err := x509.ParseCertificate(identity.Certificate[0])
	if err != nil {
		return err
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	if _, err := certificate.Verify(x509.VerifyOptions{
		Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}); err != nil {
		return err
	}
	if len(certificate.URIs) != 1 || certificate.URIs[0].String() != "dissy://party/"+expected {
		return fmt.Errorf("certificate does not name expected party %q", expected)
	}
	return nil
}

func main() {
	if err := run(os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
