package dissy

// DISSYF NAMEDPATH QUICIdentity

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/asn1"
	"fmt"
	"reflect"
	"strings"
)

// validateCATLSCredentials checks the local certificate against the chosen CA for
// both connection roles, its claimed party identity and its matching private key.
func validateCATLSCredentials(me ID, credentials TLSCredentials) error {
	root, err := x509.ParseCertificate(credentials.TrustedCA.Raw)
	if err != nil {
		return fmt.Errorf("parse trusted TLS CA: %w", err)
	}
	if !root.BasicConstraintsValid || !root.IsCA || root.KeyUsage&x509.KeyUsageCertSign == 0 {
		return fmt.Errorf("trusted TLS CA is not a certificate-signing CA")
	}
	chain := make([]*x509.Certificate, len(credentials.Certificate.Certificate))
	for index, der := range credentials.Certificate.Certificate {
		chain[index], err = x509.ParseCertificate(der)
		if err != nil {
			return fmt.Errorf("parse party %q TLS certificate: %w", me, err)
		}
	}
	// Verify each role separately: a VerifyOptions list of usages means OR.
	for _, usage := range []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth} {
		peer, err := verifyCATLSCertificate(chain, root, usage)
		if err != nil {
			return fmt.Errorf("verify party %q TLS certificate: %w", me, err)
		}
		if peer != me {
			return fmt.Errorf("party %q has TLS certificate for %q", me, peer)
		}
	}
	signer, ok := credentials.Certificate.PrivateKey.(crypto.Signer)
	if !ok || (reflect.ValueOf(signer).Kind() == reflect.Pointer && reflect.ValueOf(signer).IsNil()) {
		return fmt.Errorf("party %q TLS private key is not a signer", me)
	}
	switch key := signer.(type) {
	case ed25519.PrivateKey:
		if len(key) != ed25519.PrivateKeySize {
			return fmt.Errorf("party %q has an invalid Ed25519 TLS private key", me)
		}
	case *ed25519.PrivateKey:
		if len(*key) != ed25519.PrivateKeySize {
			return fmt.Errorf("party %q has an invalid Ed25519 TLS private key", me)
		}
	}
	publicKey, err := x509.MarshalPKIXPublicKey(signer.Public())
	if err != nil {
		return fmt.Errorf("marshal party %q TLS public key: %w", me, err)
	}
	if !bytes.Equal(publicKey, chain[0].RawSubjectPublicKeyInfo) {
		return fmt.Errorf("party %q TLS private key does not match its certificate", me)
	}
	return nil
}

// tlsPartyIdentity extracts the single canonical dissy party URI from the signed
// subject alternative name.
func tlsPartyIdentity(certificate *x509.Certificate) (ID, error) {
	if len(certificate.URIs) != 1 || certificate.URIs[0] == nil {
		return "", fmt.Errorf("TLS certificate must contain exactly one party URI")
	}
	uri := certificate.URIs[0]
	party := ID(strings.TrimPrefix(uri.Path, "/"))
	want := "dissy://party/" + string(party)
	if !party.Valid() || uri.String() != want {
		return "", fmt.Errorf("TLS certificate has an invalid party URI %q", uri)
	}
	// url.Parse normalizes schemes and empty fragments. Check the signed SAN
	// bytes as well so alternative URI spellings cannot name the same party.
	for _, extension := range certificate.Extensions {
		if !extension.Id.Equal(asn1.ObjectIdentifier{2, 5, 29, 17}) {
			continue
		}
		var names []asn1.RawValue
		rest, err := asn1.Unmarshal(extension.Value, &names)
		if err != nil || len(rest) != 0 {
			return "", fmt.Errorf("TLS certificate has an invalid subject alternative name")
		}
		for _, name := range names {
			if name.Class == asn1.ClassContextSpecific && name.Tag == 6 && string(name.Bytes) == want {
				return party, nil
			}
		}
	}
	return "", fmt.Errorf("TLS certificate party URI is not canonical")
}

// verifyCATLSCertificate verifies the certificate chain and its usage for this side
// of the handshake, then returns the authenticated party name.
func verifyCATLSCertificate(chain []*x509.Certificate, root *x509.Certificate, usage x509.ExtKeyUsage) (ID, error) {
	if len(chain) == 0 || chain[0] == nil || root == nil {
		return "", fmt.Errorf("TLS peer supplied no certificate or trusted CA")
	}
	if chain[0].IsCA {
		return "", fmt.Errorf("TLS party certificate must not be a CA")
	}
	if chain[0].KeyUsage&x509.KeyUsageDigitalSignature == 0 {
		return "", fmt.Errorf("TLS party certificate does not permit digital signatures")
	}
	roots := x509.NewCertPool()
	roots.AddCert(root)
	intermediates := x509.NewCertPool()
	for _, certificate := range chain[1:] {
		intermediates.AddCert(certificate)
	}
	if _, err := chain[0].Verify(x509.VerifyOptions{
		Roots: roots, Intermediates: intermediates,
		KeyUsages: []x509.ExtKeyUsage{usage},
	}); err != nil {
		return "", fmt.Errorf("verify CA-signed TLS certificate: %w", err)
	}
	return tlsPartyIdentity(chain[0])
}

// verifyTLSPeer checks that the peer reached by an outbound connection has the
// exact identity chosen by the local caller.
func verifyTLSPeer(chain []*x509.Certificate, credentials TLSCredentials, peer ID, usage x509.ExtKeyUsage) error {
	if credentials.TrustedCA == nil {
		return verifyPinnedTLSCertificate(chain, credentials.TrustedPeers[peer], usage)
	}
	authenticated, err := verifyCATLSCertificate(chain, credentials.TrustedCA, usage)
	if err != nil {
		return err
	}
	if authenticated != peer {
		return fmt.Errorf("TLS certificate identifies %q, expected peer %q", authenticated, peer)
	}
	return nil
}

// identifyTLSClient binds an incoming client's certificate to one configured party
// before its connection can deliver packets.
func identifyTLSClient(chain []*x509.Certificate, config PartyConfig) (ID, error) {
	if len(chain) == 0 {
		return "", fmt.Errorf("TLS peer supplied no certificate")
	}
	if config.TLS.TrustedCA != nil {
		peer, err := verifyCATLSCertificate(chain, config.TLS.TrustedCA, x509.ExtKeyUsageClientAuth)
		if err != nil {
			return "", err
		}
		if _, configured := config.Peers[peer]; !configured || peer == config.Me {
			return "", fmt.Errorf("TLS client %q is not a configured remote peer", peer)
		}
		return peer, nil
	}
	for peer, pinned := range config.TLS.TrustedPeers {
		if bytes.Equal(chain[0].Raw, pinned.Raw) {
			if err := verifyPinnedTLSCertificate(chain, pinned, x509.ExtKeyUsageClientAuth); err != nil {
				return "", fmt.Errorf("verify TLS client %q: %w", peer, err)
			}
			return peer, nil
		}
	}
	return "", fmt.Errorf("TLS client certificate is not pinned to a configured peer")
}

// verifyPinnedTLSCertificate compares the peer's leaf certificate with the
// configured pin and verifies its validity for the expected TLS role.
func verifyPinnedTLSCertificate(chain []*x509.Certificate, pinned *x509.Certificate, usage x509.ExtKeyUsage) error {
	if len(chain) == 0 || pinned == nil || !bytes.Equal(chain[0].Raw, pinned.Raw) {
		return fmt.Errorf("peer certificate does not match the pinned certificate")
	}
	roots := x509.NewCertPool()
	roots.AddCert(pinned)
	intermediates := x509.NewCertPool()
	for _, certificate := range chain[1:] {
		intermediates.AddCert(certificate)
	}
	_, err := chain[0].Verify(x509.VerifyOptions{
		Roots:         roots,
		Intermediates: intermediates,
		KeyUsages:     []x509.ExtKeyUsage{usage},
	})
	if err != nil {
		return fmt.Errorf("verify pinned certificate: %w", err)
	}
	return nil
}
