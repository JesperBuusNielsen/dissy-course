package crashboard

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
)

// remoteSupervisor contacts each node’s control agent on behalf of the board. Each HTTP
// client verifies the TLS server name configured for that node.
type remoteSupervisor struct{ clients map[string]*http.Client }

// newSupervisor loads the board’s control identity and private trust root for agents.
// The node URLs and TLS names come from deployment configuration.
func newSupervisor(config Config) (*remoteSupervisor, error) {
	root, err := os.ReadFile(config.TLSCA)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(root) {
		return nil, errors.New("control CA contains no certificate")
	}
	identity, err := tls.LoadX509KeyPair(config.TLSCert, config.TLSKey)
	if err != nil {
		return nil, err
	}
	remote := &remoteSupervisor{clients: make(map[string]*http.Client)}
	for _, node := range config.Nodes {
		transport := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: pool, Certificates: []tls.Certificate{identity}, ServerName: node.ServerName}}
		remote.clients[node.ID] = &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("control redirects are forbidden") }}
	}
	return remote, nil
}

// Status requests an observation of the named worker through its authenticated agent.
func (remote *remoteSupervisor) Status(ctx context.Context, node Node) (NodeStatus, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, node.URL+"/status?id="+url.QueryEscape(node.ID), nil)
	if err != nil {
		return NodeStatus{}, err
	}
	return remote.call(node, request)
}

// Action asks the named worker’s agent to perform a control already authorized by the
// board.
func (remote *remoteSupervisor) Action(ctx context.Context, node Node, action string) (NodeStatus, error) {
	body, err := json.Marshal(struct {
		ID     string `json:"id"`
		Action string `json:"action"`
	}{node.ID, action})
	if err != nil {
		return NodeStatus{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, node.URL+"/action", bytes.NewReader(body))
	if err != nil {
		return NodeStatus{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	return remote.call(node, request)
}

// call sends one control-plane request and checks the agent’s response before returning
// its observation to the board.
func (remote *remoteSupervisor) call(node Node, request *http.Request) (NodeStatus, error) {
	response, err := remote.clients[node.ID].Do(request)
	if err != nil {
		return NodeStatus{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return NodeStatus{}, fmt.Errorf("control response status %d", response.StatusCode)
	}
	var status NodeStatus
	decoder := json.NewDecoder(io.LimitReader(response.Body, 16384))
	if err := decoder.Decode(&status); err != nil {
		return NodeStatus{}, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return NodeStatus{}, errors.New("extra data after control response")
	}
	return status, nil
}
