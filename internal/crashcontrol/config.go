// Package crashcontrol supervises fixed teaching-bank processes. It is an
// administrative boundary outside DISSY; none of its observations or deadlines
// are protocol failure detectors.
package crashcontrol

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
)

// Config is the agent’s local authorization policy. It names the board that may issue
// controls, the private listener it can reach, and the teaching services that agent may
// operate.
type Config struct {
	// Private address or loopback address on which the host accepts control requests.
	ListenAddress string `json:"listenAddress"`
	// Trust root for the controller. CertificateFile and KeyFile identify this agent
	// to the controller.
	CAFile          string `json:"caFile"`
	CertificateFile string `json:"certificateFile"`
	KeyFile         string `json:"keyFile"`
	// DNS name the controller certificate must authenticate.
	ControllerName string `json:"controllerName"`
	// The only local services this agent can control by ID.
	Nodes []Node `json:"nodes"`
}

// Node binds a public worker ID to one local service unit and its status file. A
// control request names an ID. The agent resolves the operating-system target here.
type Node struct {
	ID         string `json:"id"`
	Role       string `json:"role"`
	Unit       string `json:"unit"`
	StatusFile string `json:"statusFile"`
}

// ReadConfig loads one agent configuration and checks its listener, trust material
// paths and worker definitions before the agent starts.
func ReadConfig(filename string) (Config, error) {
	var config Config
	file, err := os.Open(filename)
	if err != nil {
		return config, err
	}
	defer file.Close()
	decoder := json.NewDecoder(io.LimitReader(file, 64<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return config, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return config, errors.New("expected one configuration object")
	}
	return config, config.Validate()
}

// Validate checks that the listener is private or loopback and that each registered
// worker has its designated service and telemetry path.
func (config Config) Validate() error {
	host, portText, err := net.SplitHostPort(config.ListenAddress)
	if err != nil {
		return fmt.Errorf("listen address: %w", err)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.Is4() || (!ip.IsPrivate() && !ip.IsLoopback()) {
		return errors.New("control listener requires a specific private or loopback IPv4 address")
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1024 || port > 65535 {
		return errors.New("control listener requires an unprivileged TCP port")
	}
	for _, path := range []string{config.CAFile, config.CertificateFile, config.KeyFile} {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path {
			return errors.New("control credentials require absolute clean paths")
		}
	}
	if config.ControllerName == "" {
		return errors.New("controller DNS identity is required")
	}
	if len(config.Nodes) == 0 {
		return errors.New("at least one fixed worker is required")
	}
	ids, units := map[string]bool{}, map[string]bool{}
	groupBank := len(config.Nodes) == 8
	for _, node := range config.Nodes {
		if err := node.validate(groupBank); err != nil {
			return err
		}
		if ids[node.ID] || units[node.Unit] {
			return errors.New("duplicate worker identity or service unit")
		}
		ids[node.ID], units[node.Unit] = true, true
	}
	return nil
}

// validate checks a worker entry against the service names and status paths provisioned
// for that bank deployment.
func (node Node) validate(groupBank bool) error {
	if groupBank {
		role := "bank"
		switch node.ID {
		case "P1", "P2", "P3", "P4", "P5", "P6", "P7":
		case "Reader1":
			role = "reader"
		default:
			return errors.New("group bank requires P1 through P7 and Reader1")
		}
		unit := "dissy-bank7@" + node.ID + ".service"
		status := "/run/dissy-bank7-" + node.ID + "/status.json"
		if node.Role != role || node.Unit != unit || node.StatusFile != status {
			return fmt.Errorf("wrong role, unit or status path for group worker %q", node.ID)
		}
		return nil
	}
	service, role := "", ""
	switch node.ID {
	case "P1", "P2", "P3", "P4":
		service, role = "dissy-bank", "bank"
	case "Reader1":
		service, role = "dissy-reader", "reader"
	case "Reader2":
		service, role = "dissy-reader2", "reader"
	default:
		return errors.New("unknown DISSY worker identity")
	}
	if node.Role != role || node.Unit != service+".service" || node.StatusFile != "/run/"+service+"/status.json" {
		return errors.New("worker role, unit, or telemetry path does not match its fixed identity")
	}
	return nil
}

// TLSConfig verifies the control CA’s chain and the controller’s configured DNS
// name before accepting a client connection to the agent.
func (config Config) TLSConfig() (*tls.Config, error) {
	cert, err := tls.LoadX509KeyPair(config.CertificateFile, config.KeyFile)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(config.CAFile)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(data) {
		return nil, errors.New("invalid control CA")
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert},
		ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert,
		VerifyConnection: func(state tls.ConnectionState) error {
			if !authorized(state, config.ControllerName) {
				return errors.New("certificate is not the designated controller")
			}
			return nil
		},
	}, nil
}

// authorized checks the authenticated TLS peer against the controller identity
// configured for this agent.
func authorized(state tls.ConnectionState, name string) bool {
	if len(state.VerifiedChains) == 0 || len(state.PeerCertificates) == 0 {
		return false
	}
	// Match an exact SAN, not a wildcard or a CommonName fallback.
	for _, dns := range state.PeerCertificates[0].DNSNames {
		if dns == name {
			return true
		}
	}
	return false
}
