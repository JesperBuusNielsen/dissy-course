package main

import (
	"crypto/x509"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

func TestPrepareNetworkKeepsPrivateRolesSeparateAndRestartsUnchanged(t *testing.T) {
	directory, network, err := prepareNetwork(t.TempDir(), "127.0.0.1:8086", 9101)
	if err != nil {
		t.Fatal(err)
	}
	keys := make(map[string]bool)
	states := make(map[string]bool)
	var saved [][]byte
	for index, file := range network.Workers {
		config, err := readWorker(filepath.Join(directory, file))
		if err != nil {
			t.Fatal(err)
		}
		if config.Party != partyNames[index] || len(config.Peers) != 4 || config.Peers[config.Party].Address != "" {
			t.Fatalf("wrong registered role or peers: %+v", config)
		}
		if states[config.StateDirectory] {
			t.Fatal("two Parties share persistence")
		}
		states[config.StateDirectory] = true
		credentials, err := config.credentials()
		if err != nil {
			t.Fatal(err)
		}
		leaf, err := x509.ParseCertificate(credentials.Certificate.Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		roots := x509.NewCertPool()
		roots.AddCert(credentials.TrustedCA)
		if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth}}); err != nil {
			t.Fatal(err)
		}
		if len(leaf.URIs) != 1 || leaf.URIs[0].String() != "dissy://party/"+string(config.Party) {
			t.Fatalf("wrong authenticated identity: %v", leaf.URIs)
		}
		key, err := os.ReadFile(config.KeyFile)
		if err != nil {
			t.Fatal(err)
		}
		if keys[string(key)] {
			t.Fatal("two Parties share a private key")
		}
		keys[string(key)] = true
		info, err := os.Stat(config.KeyFile)
		if err != nil {
			t.Fatal(err)
		}
		// Windows permissions come from the directory ACL, as the launcher warns.
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
			t.Fatalf("private key permissions = %o", info.Mode().Perm())
		}
		saved = append(saved, key)
	}
	_, restarted, err := prepareNetwork(directory, "127.0.0.1:9999", 9990)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(restarted, network) {
		t.Fatal("restart replaced deployment configuration")
	}
	for index, file := range restarted.Workers {
		config, err := readWorker(filepath.Join(directory, file))
		if err != nil {
			t.Fatal(err)
		}
		key, err := os.ReadFile(config.KeyFile)
		if err != nil || string(key) != string(saved[index]) {
			t.Fatal("restart replaced a private key")
		}
		if config.Party == dissy.ID("Reader1") && config.HTTPAddress != "127.0.0.1:8086" {
			t.Fatal("restart changed the saved reader address")
		}
	}
}

func TestPrepareNetworkDoesNotOverwriteAnUnrelatedDirectory(t *testing.T) {
	directory := t.TempDir()
	marker := filepath.Join(directory, "other-course")
	if err := os.WriteFile(marker, []byte("leave me alone"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := prepareNetwork(directory, "127.0.0.1:8086", 9101); err == nil {
		t.Fatal("accepted a nonempty unrelated directory")
	}
	contents, err := os.ReadFile(marker)
	if err != nil || string(contents) != "leave me alone" {
		t.Fatal("modified unrelated contents")
	}
}

func TestCheckWorkerDoesNotCreateStateAndRejectsWrongIdentity(t *testing.T) {
	directory, network, err := prepareNetwork(t.TempDir(), "127.0.0.1:8086", 9101)
	if err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(directory, network.Workers[0])
	if err := checkWorker(filename); err != nil {
		t.Fatal(err)
	}
	config, err := readWorker(filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(config.StateDirectory); !os.IsNotExist(err) {
		t.Fatal("credential validation must not touch Party state")
	}
	config.Party = "P2"
	wrong := filepath.Join(directory, "wrong.json")
	if err := writeJSON(wrong, config); err != nil {
		t.Fatal(err)
	}
	if err := checkWorker(wrong); err == nil {
		t.Fatal("accepted credentials for another Party")
	}
}

func TestBank7WorkerRoster(t *testing.T) {
	base := workerConfig{Role: "bank", Party: "P7", Replicas: 7, Readers: []dissy.ID{"Reader1"}}
	base.Peers = make(map[dissy.ID]dissy.PeerConfig)
	for i, id := range []dissy.ID{"P1", "P2", "P3", "P4", "P5", "P6", "Reader1"} {
		base.Peers[id] = dissy.PeerConfig{Address: fmt.Sprintf("127.0.0.1:%d", 9101+i)}
	}
	if err := base.checkRoster(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*workerConfig){
		"missing replica":              func(c *workerConfig) { delete(c.Peers, "P6") },
		"extra peer":                   func(c *workerConfig) { c.Peers["P8"] = dissy.PeerConfig{Address: "127.0.0.1:9110"} },
		"wrong role":                   func(c *workerConfig) { c.Role = "reader" },
		"reader identity is a replica": func(c *workerConfig) { c.Readers = []dissy.ID{"P5"} },
		"unknown protocol size":        func(c *workerConfig) { c.Replicas = 6 },
	} {
		t.Run(name, func(t *testing.T) {
			c := base
			c.Peers = maps.Clone(base.Peers)
			change(&c)
			if err := c.checkRoster(); err == nil {
				t.Fatal("accepted incorrect roster")
			}
		})
	}
	reader := workerConfig{Role: "reader", Party: "Reader1", Replicas: 7, Peers: maps.Clone(base.Peers)}
	delete(reader.Peers, "Reader1")
	reader.Peers["P7"] = dissy.PeerConfig{Address: "127.0.0.1:9107"}
	if err := reader.checkRoster(); err != nil {
		t.Fatal(err)
	}
	delete(reader.Peers, "P4")
	if err := reader.checkRoster(); err == nil {
		t.Fatal("reader omitted a replica")
	}
}
