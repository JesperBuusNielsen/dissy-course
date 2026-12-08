package main

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/minica"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bank"
	"github.com/JesperBuusNielsen/dissy-course/protocols/reader"
)

// workerConfig is the deployment recipe for one OS process running a bank server or a
// reader. The worker uses it to assemble its library, configure QUIC peer
// authentication and open that Party’s persistent state.
type workerConfig struct {
	Role string `json:"role"`
	// Framework identity used for the Party and its QUIC connections.
	Party dissy.ID `json:"party"`
	// Bank network identifier carried in wallet payments and read claims.
	NID string `json:"nid"`
	// Registered reader identities that the bank-side application will accept.
	Readers []dissy.ID `json:"readers,omitempty"`
	// Chooses the replica group when assembling the protocols and the reader quorum.
	Replicas reader.ReplicaCount `json:"replicas,omitempty"`
	// Local QUIC endpoint for authenticated Party traffic.
	ListenAddress string `json:"listenAddress"`
	// Maps a remote Party ID to its network address and authentication settings.
	Peers map[dissy.ID]dissy.PeerConfig `json:"peers"`
	// Public trust root for this worker’s QUIC peers.
	CAFile string `json:"caFile"`
	// Certificate identifying this worker on QUIC connections.
	CertificateFile string `json:"certificateFile"`
	// Unencrypted teaching key paired with CertificateFile.
	KeyFile string `json:"keyFile"`
	// Directory exclusively held by this worker for its persisted execution.
	StateDirectory string `json:"stateDirectory"`
	// Loopback wallet API listener for a reader worker.
	HTTPAddress string `json:"httpAddress,omitempty"`
	// Optional telemetry file sampled by the crash-board agent.
	StatusFile string `json:"statusFile,omitempty"`
}

// networkConfig is the local coordinator’s list of worker configuration files. Each
// worker reads its own file on startup.
type networkConfig struct {
	Version int      `json:"version"`
	Workers []string `json:"workers"`
}

var partyNames = []dissy.ID{"P1", "P2", "P3", "P4", "Reader1"}

// Prepare only an empty directory. A saved configuration is reused verbatim;
// no key, certificate, address, or history is silently replaced on restart.
func prepareNetwork(directory, httpAddress string, udpBase int) (string, networkConfig, error) {
	if directory == "" {
		created, err := os.MkdirTemp("", "dissy-bank-network-")
		if err != nil {
			return "", networkConfig{}, err
		}
		directory = created
	}
	directory, err := filepath.Abs(directory)
	if err != nil {
		return "", networkConfig{}, err
	}
	if err := os.MkdirAll(directory, 0700); err != nil {
		return "", networkConfig{}, err
	}
	manifest := filepath.Join(directory, "network.json")
	var network networkConfig
	if err := readJSON(manifest, &network); err == nil {
		if network.Version != 1 || len(network.Workers) != 5 {
			return "", networkConfig{}, fmt.Errorf("unsupported or incomplete network configuration in %s", manifest)
		}
		return directory, network, nil
	} else if !os.IsNotExist(err) {
		return "", networkConfig{}, err
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return "", networkConfig{}, err
	}
	if len(entries) != 0 {
		return "", networkConfig{}, fmt.Errorf("%s is not empty and has no network.json; choose a new directory", directory)
	}
	if udpBase < 1 || udpBase > 65531 {
		return "", networkConfig{}, fmt.Errorf("UDP base must allow five ports between 1 and 65535")
	}
	if err := checkLoopbackHTTP(httpAddress); err != nil {
		return "", networkConfig{}, err
	}
	ca, err := minica.New()
	if err != nil {
		return "", networkConfig{}, err
	}
	if err := writeNew(filepath.Join(directory, "ca.pem"), certificatePEM(ca.Certificate), 0644); err != nil {
		return "", networkConfig{}, err
	}
	addresses := make(map[dissy.ID]dissy.PeerConfig)
	for index, name := range partyNames {
		addresses[name] = dissy.PeerConfig{Address: net.JoinHostPort("127.0.0.1", strconv.Itoa(udpBase+index))}
	}
	network.Version = 1
	for _, name := range partyNames {
		local := filepath.Join(directory, string(name))
		if err := os.Mkdir(local, 0700); err != nil {
			return "", networkConfig{}, err
		}
		key, err := minica.GenerateKey()
		if err != nil {
			return "", networkConfig{}, err
		}
		certificate, err := ca.Issue(string(name), &key.PublicKey)
		if err != nil {
			return "", networkConfig{}, err
		}
		privateDER, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			return "", networkConfig{}, err
		}
		if err := writeNew(filepath.Join(local, "key.pem"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateDER}), 0600); err != nil {
			return "", networkConfig{}, err
		}
		if err := writeNew(filepath.Join(local, "cert.pem"), certificatePEM(certificate), 0644); err != nil {
			return "", networkConfig{}, err
		}
		peers := make(map[dissy.ID]dissy.PeerConfig)
		for peer, address := range addresses {
			if peer != name {
				peers[peer] = address
			}
		}
		config := workerConfig{
			Role: "bank", Party: name, NID: bank.NetworkID, Readers: []dissy.ID{"Reader1"},
			ListenAddress: addresses[name].Address, Peers: peers,
			CAFile: "../ca.pem", CertificateFile: "cert.pem", KeyFile: "key.pem", StateDirectory: "persist",
		}
		if name == "Reader1" {
			config.Role, config.HTTPAddress, config.Readers = "reader", httpAddress, nil
		}
		filename := filepath.Join(string(name), "worker.json")
		if err := writeJSON(filepath.Join(directory, filename), config); err != nil {
			return "", networkConfig{}, err
		}
		network.Workers = append(network.Workers, filename)
	}
	if err := writeJSON(manifest, network); err != nil {
		return "", networkConfig{}, err
	}
	return directory, network, nil
}

// readWorker decodes a worker’s configuration and validates its role, addresses, paths
// and roster before the process opens its services.
func readWorker(filename string) (workerConfig, error) {
	var config workerConfig
	if err := readJSON(filename, &config); err != nil {
		return config, err
	}
	if config.Role != "bank" && config.Role != "reader" {
		return config, fmt.Errorf("unknown worker role %q", config.Role)
	}
	if !config.Party.Valid() || strings.TrimSpace(config.NID) == "" || config.StateDirectory == "" || config.CAFile == "" || config.CertificateFile == "" || config.KeyFile == "" {
		return config, fmt.Errorf("worker configuration is missing identity, network, state, or credential paths")
	}
	if err := config.checkRoster(); err != nil {
		return config, err
	}
	if config.Role == "reader" {
		if err := checkLoopbackHTTP(config.HTTPAddress); err != nil {
			return config, err
		}
	} else if config.HTTPAddress != "" {
		return config, fmt.Errorf("only a reader serves HTTP")
	}
	base, err := filepath.Abs(filepath.Dir(filename))
	if err != nil {
		return config, err
	}
	for _, path := range []*string{&config.StateDirectory, &config.CAFile, &config.CertificateFile, &config.KeyFile} {
		if !filepath.IsAbs(*path) {
			*path = filepath.Join(base, *path)
		}
	}
	if config.StatusFile != "" && !filepath.IsAbs(config.StatusFile) {
		config.StatusFile = filepath.Join(base, config.StatusFile)
	}
	return config, nil
}

// A group is fixed before the first activation. In particular, losing two
// connections cannot turn a seven-member protocol into a smaller one.
func (config workerConfig) checkRoster() error {
	if !config.Replicas.Valid() {
		return fmt.Errorf("replicas must be 4 or 7")
	}
	servers := config.Replicas.Servers()
	isServer := slices.Contains(servers, config.Party)
	if isServer != (config.Role == "bank") {
		return fmt.Errorf("party %q does not have role %q in this group", config.Party, config.Role)
	}
	if config.Role == "reader" && len(config.Readers) != 0 {
		return fmt.Errorf("only bank workers configure registered readers")
	}
	expected := make(map[dissy.ID]bool)
	for _, server := range servers {
		if server != config.Party {
			expected[server] = true
		}
	}
	for _, id := range config.Readers {
		if !id.Valid() || id == "order" || slices.Contains(servers, id) || expected[id] {
			return fmt.Errorf("invalid or duplicate registered reader %q", id)
		}
		expected[id] = true
	}
	for id := range expected {
		if config.Peers[id].Address == "" {
			return fmt.Errorf("missing peer address for %s", id)
		}
	}
	for id, peer := range config.Peers {
		if !id.Valid() || id == config.Party || peer.Address == "" {
			return fmt.Errorf("invalid transport peer %q", id)
		}
		// The deployed four-server readers also have each other's addresses.
		if !expected[id] && (config.Role == "bank" || config.Replicas == 7) {
			return fmt.Errorf("unexpected peer %s", id)
		}
	}
	return nil
}

// credentials loads this Party’s own TLS identity and the public information used to
// authenticate its peers.
func (config workerConfig) credentials() (dissy.TLSCredentials, error) {
	certificate, err := tls.LoadX509KeyPair(config.CertificateFile, config.KeyFile)
	if err != nil {
		return dissy.TLSCredentials{}, err
	}
	leaf, err := x509.ParseCertificate(certificate.Certificate[0])
	if err != nil {
		return dissy.TLSCredentials{}, err
	}
	if now := time.Now(); now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
		return dissy.TLSCredentials{}, fmt.Errorf("%s certificate is not currently valid (expires %s); explicitly provision valid credentials or start a fresh network directory", config.Party, leaf.NotAfter.UTC().Format(time.RFC3339))
	}
	public, err := os.ReadFile(config.CAFile)
	if err != nil {
		return dissy.TLSCredentials{}, err
	}
	block, rest := pem.Decode(public)
	if block == nil || block.Type != "CERTIFICATE" || len(rest) != 0 {
		return dissy.TLSCredentials{}, fmt.Errorf("CA file must contain one PEM certificate")
	}
	ca, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return dissy.TLSCredentials{}, err
	}
	return dissy.TLSCredentials{Certificate: certificate, TrustedCA: ca}, nil
}

// Deployment validation has no network or persistence side effects. Starting
// the worker still performs the framework's full transport validation.
func checkWorker(filename string) error {
	config, err := readWorker(filename)
	if err != nil {
		return err
	}
	credentials, err := config.credentials()
	if err != nil {
		return err
	}
	leaf, err := x509.ParseCertificate(credentials.Certificate.Certificate[0])
	if err != nil {
		return err
	}
	if len(leaf.URIs) != 1 || leaf.URIs[0].String() != "dissy://party/"+string(config.Party) {
		return fmt.Errorf("certificate does not identify configured Party %s", config.Party)
	}
	roots := x509.NewCertPool()
	roots.AddCert(credentials.TrustedCA)
	for _, usage := range []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth} {
		if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{usage}}); err != nil {
			return err
		}
	}
	fmt.Printf("%s %s on %s; certificate expires %s\n", config.Role, config.Party, config.NID, leaf.NotAfter.UTC().Format(time.RFC3339))
	return nil
}

// checkLoopbackHTTP limits the worker’s HTTP listener to the local machine. A deployed
// reader can be reached through its separate HTTPS front end.
func checkLoopbackHTTP(address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port == "" || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		return fmt.Errorf("HTTP address must use a loopback IP and port; public access requires a separately configured HTTPS reverse proxy")
	}
	return nil
}

func certificatePEM(certificate *x509.Certificate) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificate.Raw})
}

// writeNew creates a provisioning file exclusively so preparing a network cannot
// overwrite an existing identity.
func writeNew(path string, body []byte, mode os.FileMode) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(body)
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

// writeJSON creates a new configuration file for the coordinator or one of its workers.
func writeJSON(filename string, value any) error {
	body, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return writeNew(filename, append(body, '\n'), 0600)
}

func readJSON(filename string, target any) error {
	file, err := os.Open(filename)
	if err != nil {
		return err
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("read %s: %w", filename, err)
	}
	if decoder.Decode(new(any)) != io.EOF {
		return fmt.Errorf("read %s: unexpected trailing data", filename)
	}
	return nil
}
