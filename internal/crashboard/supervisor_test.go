package crashboard

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func controlCertificate(t *testing.T, ca *x509.Certificate, caKey *ecdsa.PrivateKey, name string, usage x509.ExtKeyUsage) ([]byte, []byte, *x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	number, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: number, Subject: pkix.Name{CommonName: name}, DNSNames: []string{name}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage}, BasicConstraintsValid: true}
	if ca == nil {
		template.IsCA = true
		template.KeyUsage |= x509.KeyUsageCertSign
		template.ExtKeyUsage = nil
		ca, caKey = template, key
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private}), certificate, key
}

func TestSupervisorUsesMutualTLSAndChecksServerIdentity(t *testing.T) {
	rootPEM, _, root, key := controlCertificate(t, nil, nil, "control-root", x509.ExtKeyUsageAny)
	serverPEM, serverKey, _, _ := controlCertificate(t, root, key, "p1.control", x509.ExtKeyUsageServerAuth)
	clientPEM, clientKey, _, _ := controlCertificate(t, root, key, "board.control", x509.ExtKeyUsageClientAuth)
	serverIdentity, err := tls.X509KeyPair(serverPEM, serverKey)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(rootPEM)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || r.TLS.PeerCertificates[0].DNSNames[0] != "board.control" {
			t.Error("missing authenticated board identity")
			http.Error(w, "unauthorized", 403)
			return
		}
		if r.URL.Path != "/status" || r.URL.Query().Get("id") != "P1" {
			t.Error("wrong supervisor request")
		}
		writeJSON(w, 200, NodeStatus{ID: "P1", Role: "bank", State: "running"})
	})
	server := httptest.NewUnstartedServer(handler)
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{serverIdentity}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots}
	server.StartTLS()
	defer server.Close()
	dir := t.TempDir()
	for name, data := range map[string][]byte{"ca.pem": rootPEM, "cert.pem": clientPEM, "key.pem": clientKey} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	node := Node{ID: "P1", Role: "bank", URL: server.URL, ServerName: "p1.control"}
	config := Config{TLSCA: filepath.Join(dir, "ca.pem"), TLSCert: filepath.Join(dir, "cert.pem"), TLSKey: filepath.Join(dir, "key.pem"), Nodes: []Node{node}}
	remote, err := newSupervisor(config)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if value, err := remote.Status(ctx, node); err != nil || value.ID != "P1" {
		t.Fatalf("mTLS status: %+v %v", value, err)
	}
	config.Nodes[0].ServerName = "other.control"
	wrong, err := newSupervisor(config)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wrong.Status(ctx, node); err == nil {
		t.Fatal("accepted wrong server identity")
	}
	noIdentity := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, ServerName: "p1.control"}}, Timeout: 3 * time.Second}
	if response, err := noIdentity.Get(server.URL + "/status?id=P1"); err == nil {
		response.Body.Close()
		t.Fatal("agent accepted client without certificate")
	}
}
