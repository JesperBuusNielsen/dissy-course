package dissy

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

func useCATrust(client, server *PartyConfig, material testTLSMaterial) {
	for _, config := range []*PartyConfig{client, server} {
		config.TLS.TrustedPeers = nil
		config.TLS.TrustedCA = material.ca
	}
}

func TestQUICCAAuthenticatesNamedPeers(t *testing.T) {
	pair := newQUICConnectionTransportPair(t, useCATrust)
	client, server := connectQUICPair(t, pair)
	if client.Peer() != networkParty2 || server.Peer() != networkParty1 {
		t.Fatal("incorrect CA-authenticated peers")
	}
	want := NewMessagePacket(BaseSID, networkParty1, networkParty2, networkMID, "hello")
	if err := client.SendPacket(want); err != nil {
		t.Fatal(err)
	}
	got, err := server.ReceivePacket()
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("CA-authenticated packet = %+v, %v; want %+v", got, err, want)
	}
}

func TestQUICCARejectsWrongServer(t *testing.T) {
	for _, reason := range []string{"same CA wrong party", "other CA"} {
		t.Run(reason, func(t *testing.T) {
			pair := newQUICConnectionTransportPair(t, useCATrust, func(client, server *PartyConfig, material testTLSMaterial) {
				if reason == "same CA wrong party" {
					server.Me = "party3"
					server.TLS.Certificate = material.identities[server.Me]
				} else {
					other := newTestTLSMaterial(t, networkParty2)
					server.TLS.Certificate = other.identities[networkParty2]
					server.TLS.TrustedCA = other.ca
				}
			})
			connection, err := pair.party1.Connect(networkParty2)
			if connection != nil {
				_ = connection.Close()
			}
			if err == nil {
				t.Fatal("QUIC accepted the wrong CA-authenticated server")
			}
		})
	}
}

func TestQUICCARejectsUnconfiguredClient(t *testing.T) {
	for _, trusted := range []ID{"party3", ID(strings.ToUpper(string(networkParty1)))} {
		t.Run(string(trusted), func(t *testing.T) {
			pair := newQUICConnectionTransportPair(t, useCATrust, func(client, server *PartyConfig, material testTLSMaterial) {
				settings := server.Peers[networkParty1]
				delete(server.Peers, networkParty1)
				server.Peers[trusted] = settings
			})
			connection, err := pair.party1.Connect(networkParty2)
			if err != nil {
				return
			}
			defer connection.Close()
			// TLS 1.3 may finish the client's side before its rejection arrives.
			select {
			case <-connection.(*quicPacketConn).conn.Context().Done():
			case <-time.After(2 * time.Second):
				t.Fatal("QUIC connection survived an unconfigured client identity")
			}
		})
	}
}

// This fixture can sign intentionally invalid certificates, unlike minica.
func newCAAuthIdentity(t *testing.T, edit func(root, leaf *x509.Certificate)) TLSCredentials {
	t.Helper()
	rootKey, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	root := &x509.Certificate{
		Subject:   pkix.Name{CommonName: "CA authentication test"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageCertSign,
	}
	leaf := &x509.Certificate{
		Subject:   pkix.Name{CommonName: "P1"},
		URIs:      []*url.URL{{Scheme: "dissy", Host: "party", Path: "/P1"}},
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour),
		BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
	}
	if edit != nil {
		edit(root, leaf)
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, root, root, &rootKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	root, err = x509.ParseCertificate(rootDER)
	if err != nil {
		t.Fatal(err)
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, root, &key.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	return TLSCredentials{
		TrustedCA:   root,
		Certificate: tls.Certificate{Certificate: [][]byte{leafDER, rootDER}, PrivateKey: key},
	}
}

func TestCATLSCertificateValidation(t *testing.T) {
	cases := []struct {
		name string
		edit func(root, leaf *x509.Certificate)
	}{
		{"expired leaf", func(_, leaf *x509.Certificate) { leaf.NotAfter = time.Now().Add(-time.Second) }},
		{"future leaf", func(_, leaf *x509.Certificate) { leaf.NotBefore = time.Now().Add(time.Minute) }},
		{"expired root", func(root, _ *x509.Certificate) { root.NotAfter = time.Now().Add(-time.Second) }},
		{"client only", func(_, leaf *x509.Certificate) { leaf.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth} }},
		{"server only", func(_, leaf *x509.Certificate) { leaf.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth} }},
		{"CA leaf", func(_, leaf *x509.Certificate) { leaf.IsCA = true }},
		{"non signing leaf", func(_, leaf *x509.Certificate) { leaf.KeyUsage = x509.KeyUsageKeyEncipherment }},
		{"no party URI", func(_, leaf *x509.Certificate) { leaf.URIs = nil; leaf.DNSNames = []string{"P1"} }},
		{"multiple identities", func(_, leaf *x509.Certificate) {
			leaf.URIs = append(leaf.URIs, &url.URL{Scheme: "dissy", Host: "party", Path: "/P2"})
		}},
		{"duplicate identity", func(_, leaf *x509.Certificate) { leaf.URIs = append(leaf.URIs, leaf.URIs[0]) }},
		{"escaped identity", func(_, leaf *x509.Certificate) { leaf.URIs[0].RawPath = "/%50%31" }},
		{"query", func(_, leaf *x509.Certificate) { leaf.URIs[0].RawQuery = "extra=identity" }},
		{"fragment", func(_, leaf *x509.Certificate) { leaf.URIs[0].Fragment = "P2" }},
		{"empty ID", func(_, leaf *x509.Certificate) { leaf.URIs[0].Path = "/" }},
		{"invalid ID", func(_, leaf *x509.Certificate) { leaf.URIs[0].Path = "/P-1" }},
		{"case alias", func(_, leaf *x509.Certificate) { leaf.URIs[0].Path = "/p1" }},
		{"non CA root", func(root, _ *x509.Certificate) { root.IsCA = false }},
		{"non signing root", func(root, _ *x509.Certificate) { root.KeyUsage = x509.KeyUsageDigitalSignature }},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			credentials := newCAAuthIdentity(t, test.edit)
			if err := validateTLSCredentials("P1", nil, credentials); err == nil {
				t.Fatal("invalid CA credentials were accepted")
			}
		})
	}
	credentials := newCAAuthIdentity(t, func(_, leaf *x509.Certificate) {
		leaf.Subject.CommonName = "AnotherParty"
		leaf.DNSNames = []string{"irrelevant.example"}
	})
	if err := validateTLSCredentials("P1", nil, credentials); err != nil {
		t.Fatalf("valid URI identity was rejected: %v", err)
	}
}

func TestCATLSPeerChecksIdentityAndUsage(t *testing.T) {
	credentials := newCAAuthIdentity(t, nil)
	leaf, err := x509.ParseCertificate(credentials.Certificate.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	chain := []*x509.Certificate{leaf}
	if err := verifyTLSPeer(chain, credentials, "P1", x509.ExtKeyUsageServerAuth); err != nil {
		t.Fatal(err)
	}
	for _, peer := range []ID{"P2", "p1"} {
		if err := verifyTLSPeer(chain, credentials, peer, x509.ExtKeyUsageServerAuth); err == nil {
			t.Fatalf("certificate for P1 authenticated as %q", peer)
		}
	}
	if _, err := identifyTLSClient(chain, PartyConfig{Me: "P1", Peers: map[ID]PeerConfig{"P1": {}}, TLS: &credentials}); err == nil {
		t.Fatal("own identity was accepted as a remote client")
	}
	for _, usage := range []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth} {
		singleRole := newCAAuthIdentity(t, func(_, leaf *x509.Certificate) { leaf.ExtKeyUsage = []x509.ExtKeyUsage{usage} })
		leaf, err := x509.ParseCertificate(singleRole.Certificate.Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		otherUsage := x509.ExtKeyUsageClientAuth
		if usage == otherUsage {
			otherUsage = x509.ExtKeyUsageServerAuth
		}
		if _, err := verifyCATLSCertificate([]*x509.Certificate{leaf}, singleRole.TrustedCA, otherUsage); err == nil {
			t.Fatal("certificate authenticated in the wrong TLS role")
		}
	}
}

func TestCATLSRejectsNormalizedURIs(t *testing.T) {
	for _, uri := range []string{"DISSY://party/P1", "dissy://party/P1#"} {
		t.Run(uri, func(t *testing.T) {
			san, err := asn1.Marshal([]asn1.RawValue{{Class: asn1.ClassContextSpecific, Tag: 6, Bytes: []byte(uri)}})
			if err != nil {
				t.Fatal(err)
			}
			credentials := newCAAuthIdentity(t, func(_, leaf *x509.Certificate) {
				leaf.ExtraExtensions = []pkix.Extension{{Id: asn1.ObjectIdentifier{2, 5, 29, 17}, Value: san}}
			})
			if err := validateTLSCredentials("P1", nil, credentials); err == nil {
				t.Fatal("noncanonical signed URI was accepted")
			}
		})
	}
}

func TestCATLSCredentialsRejectConfigurationMistakes(t *testing.T) {
	for _, mistake := range []string{"both modes", "wrong local identity", "wrong key", "nil signer", "nil Ed25519 key", "short Ed25519 key", "bad root DER", "forged root fields"} {
		t.Run(mistake, func(t *testing.T) {
			credentials := newCAAuthIdentity(t, nil)
			me := ID("P1")
			switch mistake {
			case "both modes":
				credentials.TrustedPeers = map[ID]*x509.Certificate{"P2": credentials.TrustedCA}
			case "wrong local identity":
				me = "P2"
			case "wrong key":
				credentials.Certificate.PrivateKey = newCAAuthIdentity(t, nil).Certificate.PrivateKey
			case "nil signer":
				credentials.Certificate.PrivateKey = (*ecdsa.PrivateKey)(nil)
			case "nil Ed25519 key":
				credentials.Certificate.PrivateKey = ed25519.PrivateKey(nil)
			case "short Ed25519 key":
				credentials.Certificate.PrivateKey = make(ed25519.PrivateKey, 3)
			case "bad root DER":
				credentials.TrustedCA.Raw = []byte("not a certificate")
			case "forged root fields":
				credentials.TrustedCA, _ = x509.ParseCertificate(credentials.Certificate.Certificate[0])
				credentials.TrustedCA.IsCA = true
				credentials.TrustedCA.KeyUsage = x509.KeyUsageCertSign
			}
			if err := validateTLSCredentials(me, nil, credentials); err == nil {
				t.Fatal("invalid CA configuration was accepted")
			}
		})
	}
}

func TestCATLSCredentialsCloneOwnsTrustAnchor(t *testing.T) {
	credentials := newCAAuthIdentity(t, nil)
	cloned, err := cloneTLSCredentials(credentials)
	if err != nil {
		t.Fatal(err)
	}
	if cloned.TrustedCA == credentials.TrustedCA {
		t.Fatal("clone retained caller-owned trust anchor")
	}
	credentials.TrustedCA.Raw[0] ^= 0xff
	credentials.TrustedCA.IsCA = false
	credentials.TrustedCA.NotAfter = time.Time{}
	credentials.Certificate.Certificate[0][0] ^= 0xff
	if err := validateTLSCredentials("P1", nil, cloned); err != nil {
		t.Fatalf("caller mutation changed cloned CA credentials: %v", err)
	}
}
