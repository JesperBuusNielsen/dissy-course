// Package minica is a small, in-memory certificate authority for the teaching
// examples. Each party generates its own key; the CA certifies its public key.
package minica

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"net/url"
	"time"
)

// CA keeps its signing key separate from the public trust anchor.
type CA struct {
	// Certificate is the root that parties receive through a trusted setup
	// channel and use when checking a peer.
	Certificate *x509.Certificate
	key         *ecdsa.PrivateKey
}

// GenerateKey creates a signing key, not a TLS ephemeral key-exchange key.
// Go 1.26 and later normally use their internal secure source regardless of
// the reader argument; crypto/rand.Reader also documents the intended source.
// DISSYF SNIPPET MiniCAKey BEGIN
func GenerateKey() (*ecdsa.PrivateKey, error) {
	return ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
}

// DISSYF SNIPPET MiniCAKey END

// New creates a fresh CA. Its self-signature does not establish trust: callers
// must provision an authentic copy of Certificate to the participating parties.
func New() (*CA, error) {
	key, err := GenerateKey()
	if err != nil {
		return nil, err
	}
	template := rootTemplate()
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	certificate, err := parseCertificate(der, err)
	if err != nil {
		return nil, err
	}
	return &CA{Certificate: certificate, key: key}, nil
}

// Issue certifies the supplied party name and public key. The caller must have
// established that this is the authorized name/key binding before calling Issue.
// This example is not an enrollment service and never requests a party's secret key.
// DISSYF SNIPPET MiniCAIssue BEGIN
func (ca *CA) Issue(party string, publicKey *ecdsa.PublicKey) (*x509.Certificate, error) {
	template, err := ca.partyTemplate(party, publicKey)
	if err != nil {
		return nil, err
	}
	der, err := x509.CreateCertificate(
		rand.Reader, template, ca.Certificate, publicKey, ca.key,
	)
	return parseCertificate(der, err)
}

// DISSYF SNIPPET MiniCAIssue END

// rootTemplate gives the teaching root permission to sign endpoint certificates
// and sets a finite validity period.
func rootTemplate() *x509.Certificate {
	now := time.Now()
	return &x509.Certificate{
		Subject:               pkix.Name{CommonName: "DISSY teaching CA"},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(30 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
	}
}

// partyTemplate records the DISSY party name as a URI and authorizes the leaf
// key for both ends of a TLS connection. Its expiry is bounded by the CA's own
// expiry.
func (ca *CA) partyTemplate(party string, publicKey *ecdsa.PublicKey) (*x509.Certificate, error) {
	if ca == nil || ca.Certificate == nil || ca.key == nil {
		return nil, fmt.Errorf("uninitialized certificate authority")
	}
	if !validPartyName(party) {
		return nil, fmt.Errorf("invalid party name %q", party)
	}
	if publicKey == nil || publicKey.Curve != elliptic.P384() || publicKey.X == nil || publicKey.Y == nil {
		return nil, fmt.Errorf("party %q requires a P-384 public key", party)
	}
	if _, err := publicKey.Bytes(); err != nil {
		return nil, fmt.Errorf("invalid public key for party %q: %w", party, err)
	}
	now := time.Now()
	expires := now.Add(24 * time.Hour)
	if ca.Certificate.NotAfter.Before(expires) {
		expires = ca.Certificate.NotAfter
	}
	if now.Before(ca.Certificate.NotBefore) || !now.Before(expires) {
		return nil, fmt.Errorf("certificate authority is outside its validity period")
	}
	return &x509.Certificate{
		Subject:   pkix.Name{CommonName: party},
		URIs:      []*url.URL{{Scheme: "dissy", Host: "party", Path: "/" + party}},
		NotBefore: now.Add(-time.Minute),
		NotAfter:  expires,
		KeyUsage:  x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{
			x509.ExtKeyUsageClientAuth,
			x509.ExtKeyUsageServerAuth,
		},
		BasicConstraintsValid: true,
	}, nil
}

// These names are DISSY IDs, not DNS hostnames: case is significant.
func validPartyName(party string) bool {
	if party == "" {
		return false
	}
	for _, ch := range party {
		if !(ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9') {
			return false
		}
	}
	return true
}

// parseCertificate turns successful signing output into the X.509 certificate
// used by the setup code.
func parseCertificate(der []byte, err error) (*x509.Certificate, error) {
	if err != nil {
		return nil, err
	}
	return x509.ParseCertificate(der)
}
