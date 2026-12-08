package minica

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"testing"
	"time"
)

func TestIssueBindsNameAndPublicKey(t *testing.T) {
	ca, err := New()
	if err != nil {
		t.Fatal(err)
	}
	key, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := ca.Issue("P1", &key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	if !certificate.PublicKey.(*ecdsa.PublicKey).Equal(&key.PublicKey) ||
		len(certificate.URIs) != 1 || certificate.URIs[0].String() != "dissy://party/P1" {
		t.Fatal("certificate did not bind the supplied party name and public key")
	}
	for _, cert := range []*x509.Certificate{ca.Certificate, certificate} {
		if cert.PublicKey.(*ecdsa.PublicKey).Curve != elliptic.P384() || cert.SignatureAlgorithm != x509.ECDSAWithSHA384 {
			t.Fatalf("%s: expected a P-384 key and ECDSA/SHA-384 signature", cert.Subject)
		}
	}
	if err := certificate.CheckSignatureFrom(ca.Certificate); err != nil {
		t.Fatal(err)
	}
	if err := ca.Certificate.CheckSignatureFrom(ca.Certificate); err != nil {
		t.Fatal("CA root is not self-signed:", err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca.Certificate)
	for _, usage := range []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth} {
		if _, err := certificate.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{usage}}); err != nil {
			t.Fatal(err)
		}
	}
	if certificate.SerialNumber.Sign() <= 0 || certificate.NotAfter.After(ca.Certificate.NotAfter) {
		t.Fatal("invalid serial number or lifetime")
	}
	another, err := ca.Issue("P1", &key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	if certificate.SerialNumber.Cmp(another.SerialNumber) == 0 {
		t.Fatal("reissuance reused its certificate serial number")
	}
	otherCA, err := New()
	if err != nil {
		t.Fatal(err)
	}
	if err := certificate.CheckSignatureFrom(otherCA.Certificate); err == nil {
		t.Fatal("a different CA verified this certificate")
	}
}

func TestIssueRejectsInvalidRequests(t *testing.T) {
	ca, err := New()
	if err != nil {
		t.Fatal(err)
	}
	key, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", "P/1", "P 1", "P%31", "Pæ"} {
		if _, err := ca.Issue(name, &key.PublicKey); err == nil {
			t.Fatalf("accepted invalid name %q", name)
		}
	}
	if _, err := ca.Issue("P1", nil); err == nil {
		t.Fatal("accepted a nil public key")
	}
	otherKey, err := ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ca.Issue("P1", &otherKey.PublicKey); err == nil {
		t.Fatal("accepted an unsupported public key")
	}
	var absent *CA
	if _, err := absent.Issue("P1", &key.PublicKey); err == nil {
		t.Fatal("accepted an uninitialized CA")
	}
	ca.Certificate.NotAfter = time.Now().Add(-time.Minute)
	if _, err := ca.Issue("P1", &key.PublicKey); err == nil {
		t.Fatal("issued a certificate from an expired CA")
	}
}
