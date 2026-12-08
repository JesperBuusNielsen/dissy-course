package dissy

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"maps"
	"slices"
)

// TransportMode records how a party exchanges messages. The launcher wires a
// concrete Transport, and recovery checks the mode against the saved cut.
type TransportMode string

const (
	TransportInMemory TransportMode = "inmem"
	TransportQUIC     TransportMode = "quic"
	// transportTCPTest exercises framing and reliability without TLS. It is
	// deliberately not an exported or deployable framework mode.
	transportTCPTest TransportMode = "tcp-test"
)

// PeerConfig is the UDP network address of one named QUIC peer.
type PeerConfig struct {
	Address string
}

// TLSCredentials contain one transport's private identity and either exact peer
// certificate pins or a CA trust anchor. The certificate authenticates a peer.
// PrivateKey may be a shared crypto.Signer and must not be mutated after setup.
type TLSCredentials struct {
	// The local certificate chain and its signing key, used for both ends of a
	// mutual TLS connection.
	Certificate tls.Certificate
	// Exact certificates provisioned for named peers in pinning mode.
	TrustedPeers map[ID]*x509.Certificate
	// TrustedCA enables CA authentication using a single dissy://party/<ID>
	// URI SAN per certificate. It cannot be combined with TrustedPeers.
	TrustedCA *x509.Certificate
}

// QUICConfig contains every identity, addressing, and credential input needed
// by a QUIC Transport. Parties do not retain these secrets.
type QUICConfig struct {
	Me            ID
	ListenAddress string
	// Directory used for dialing and for admitting incoming authenticated party
	// identities.
	Peers       map[ID]PeerConfig
	Credentials TLSCredentials
}

// PartyConfig describes a local identity, its network peers and credentials
// for the connection layer. A launcher wires the protocol Party separately.
type PartyConfig struct {
	// The party name that owns this connector and its local TLS identity.
	Me ID
	// Test drivers use this to configure party-wide corruption when they
	// assemble participants. A connector authenticates the peer independently
	// of that choice.
	Corrupted bool
	// Chooses the connection mode for this configuration. The zero value means
	// INMEM.
	Transport TransportMode
	// Local address bound by the connector. A peer's dial address comes from
	// Peers.
	ListenAddress string
	// The remote parties this local identity can contact, indexed by party ID.
	Peers map[ID]PeerConfig
	// The local credentials and peer trust configuration required for
	// authenticated QUIC.
	TLS *TLSCredentials
}

// transportMode selects INMEM when a party configuration leaves the transport
// unspecified.
func (config PartyConfig) transportMode() TransportMode {
	if config.Transport == "" {
		return TransportInMemory
	}
	return config.Transport
}

// validate checks the local and peer identities and their addressing for a public
// transport setup.
func (config PartyConfig) validate(requireTransport bool) error {
	return config.validateMode(requireTransport, false)
}

// validateMode checks identity, peer addresses and credentials against the
// requested mode, optionally accepting the connection test fixture.
func (config PartyConfig) validateMode(requireTransport, allowInternalTCP bool) error {
	if !config.Me.Valid() {
		return fmt.Errorf("invalid local party ID %q", config.Me)
	}
	mode := config.transportMode()
	if mode != TransportInMemory && mode != TransportQUIC && !(allowInternalTCP && mode == transportTCPTest) {
		return fmt.Errorf("party %q has invalid transport mode %q", config.Me, mode)
	}
	if requireTransport && mode == TransportInMemory {
		return fmt.Errorf("party %q cannot attach a connection transport in in-memory mode", config.Me)
	}
	if requireTransport && config.ListenAddress == "" {
		return fmt.Errorf("party %q has an empty listen address", config.Me)
	}
	for peer, peerConfig := range config.Peers {
		if !peer.Valid() {
			return fmt.Errorf("party %q has invalid peer ID %q", config.Me, peer)
		}
		if peer == config.Me {
			return fmt.Errorf("party %q lists itself as a network peer", config.Me)
		}
		if peerConfig.Address == "" {
			return fmt.Errorf("party %q has an empty address for peer %q", config.Me, peer)
		}
	}
	if mode == TransportQUIC {
		if config.TLS == nil {
			return fmt.Errorf("party %q has no TLS credentials", config.Me)
		}
		if err := validateTLSCredentials(config.Me, config.Peers, *config.TLS); err != nil {
			return err
		}
	}
	return nil
}

// validate checks the complete local identity, peer directory and trust
// configuration before binding a UDP socket.
func (config QUICConfig) validate() error {
	if !config.Me.Valid() {
		return fmt.Errorf("invalid local party ID %q", config.Me)
	}
	if config.ListenAddress == "" {
		return fmt.Errorf("party %q has an empty listen address", config.Me)
	}
	for peer, peerConfig := range config.Peers {
		if !peer.Valid() {
			return fmt.Errorf("party %q has invalid peer ID %q", config.Me, peer)
		}
		if peer == config.Me {
			return fmt.Errorf("party %q lists itself as a network peer", config.Me)
		}
		if peerConfig.Address == "" {
			return fmt.Errorf("party %q has an empty address for peer %q", config.Me, peer)
		}
	}
	return validateTLSCredentials(config.Me, config.Peers, config.Credentials)
}

// validateTLSCredentials checks the launcher's chosen trust model. The CA mode
// validates the local credentials, and the pin mode assigns one distinct
// certificate to each configured peer.
func validateTLSCredentials(me ID, peers map[ID]PeerConfig, credentials TLSCredentials) error {
	if len(credentials.Certificate.Certificate) == 0 || credentials.Certificate.PrivateKey == nil {
		return fmt.Errorf("party %q has an incomplete TLS certificate", me)
	}
	if credentials.TrustedCA != nil {
		if len(credentials.TrustedPeers) != 0 {
			return fmt.Errorf("party %q combines a trusted CA with TLS peer pins", me)
		}
		return validateCATLSCredentials(me, credentials)
	}
	seenCertificates := make(map[string]ID, len(credentials.TrustedPeers))
	for peer := range peers {
		certificate := credentials.TrustedPeers[peer]
		if certificate == nil || len(certificate.Raw) == 0 {
			return fmt.Errorf("party %q has no trusted TLS certificate for peer %q", me, peer)
		}
		fingerprint := string(certificate.Raw)
		if other, duplicate := seenCertificates[fingerprint]; duplicate {
			return fmt.Errorf("party %q assigns one TLS certificate to both %q and %q", me, other, peer)
		}
		seenCertificates[fingerprint] = peer
	}
	for peer := range credentials.TrustedPeers {
		if _, configured := peers[peer]; !configured {
			return fmt.Errorf("party %q trusts TLS certificate for unconfigured peer %q", me, peer)
		}
	}
	return nil
}

// validateTransportConfig requires an explicitly networked configuration matching
// the connector being constructed.
func validateTransportConfig(config PartyConfig, mode TransportMode) error {
	if err := config.validateMode(true, mode == transportTCPTest); err != nil {
		return err
	}
	if config.transportMode() != mode {
		return fmt.Errorf("party %q uses %q transport, not %s", config.Me, config.transportMode(), mode)
	}
	return nil
}

// clonePartyConfig takes a stable copy of transport metadata before a connector
// starts using it.
func clonePartyConfig(config PartyConfig) (PartyConfig, error) {
	config.Transport = config.transportMode()
	config.Peers = maps.Clone(config.Peers)
	if config.TLS != nil {
		credentials, err := cloneTLSCredentials(*config.TLS)
		if err != nil {
			return PartyConfig{}, err
		}
		config.TLS = &credentials
	}
	return config, nil
}

// cloneQUICConfig detaches the peer directory and certificates from the launcher's
// configuration.
func cloneQUICConfig(config QUICConfig) (QUICConfig, error) {
	config.Peers = maps.Clone(config.Peers)
	credentials, err := cloneTLSCredentials(config.Credentials)
	if err != nil {
		return QUICConfig{}, err
	}
	config.Credentials = credentials
	return config, nil
}

// cloneTLSCredentials copies mutable certificate metadata while preserving the
// handle to the local private signing key.
func cloneTLSCredentials(credentials TLSCredentials) (TLSCredentials, error) {
	trustedPeers := credentials.TrustedPeers
	credentials.Certificate.Certificate = cloneByteSlices(credentials.Certificate.Certificate)
	credentials.Certificate.OCSPStaple = slices.Clone(credentials.Certificate.OCSPStaple)
	credentials.Certificate.SignedCertificateTimestamps = cloneByteSlices(credentials.Certificate.SignedCertificateTimestamps)
	credentials.Certificate.SupportedSignatureAlgorithms = slices.Clone(credentials.Certificate.SupportedSignatureAlgorithms)
	// Leaf is a parsed cache of Certificate[0]. Clearing it avoids retaining a
	// caller-owned mutable x509.Certificate pointer.
	credentials.Certificate.Leaf = nil
	if credentials.TrustedCA != nil {
		cloned, err := x509.ParseCertificate(slices.Clone(credentials.TrustedCA.Raw))
		if err != nil {
			return TLSCredentials{}, fmt.Errorf("clone trusted TLS CA: %w", err)
		}
		credentials.TrustedCA = cloned
	}
	credentials.TrustedPeers = make(map[ID]*x509.Certificate, len(trustedPeers))
	for peer, certificate := range trustedPeers {
		if certificate == nil {
			credentials.TrustedPeers[peer] = nil
			continue
		}
		cloned, err := x509.ParseCertificate(slices.Clone(certificate.Raw))
		if err != nil {
			return TLSCredentials{}, fmt.Errorf("clone trusted TLS certificate for peer %q: %w", peer, err)
		}
		credentials.TrustedPeers[peer] = cloned
	}
	return credentials, nil
}

// partyConfig supplies the connection adapter with addressing and credentials from
// the enclosing QUIC transport.
func (config QUICConfig) partyConfig() PartyConfig {
	credentials := config.Credentials
	return PartyConfig{
		Me:            config.Me,
		Transport:     TransportQUIC,
		ListenAddress: config.ListenAddress,
		Peers:         config.Peers,
		TLS:           &credentials,
	}
}

// cloneByteSlices copies every byte string, including the DER entries in the local
// certificate chain.
func cloneByteSlices(values [][]byte) [][]byte {
	cloned := make([][]byte, len(values))
	for index, value := range values {
		cloned[index] = append([]byte(nil), value...)
	}
	return cloned
}
