package walletkey_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"reflect"
	"testing"

	"github.com/JesperBuusNielsen/dissy-course/walletkey"
)

func TestActualBrowserWorkerInteroperatesInBothDirections(t *testing.T) {
	node := os.Getenv("DISSY_KEYFILE_NODE")
	if node == "" {
		node = "node"
	}
	path, err := exec.LookPath(node)
	if err != nil {
		t.Skip("browser interoperability needs Node.js on PATH or DISSY_KEYFILE_NODE")
	}
	key := newKey(t)
	file := export(t, key, password)
	request, err := json.Marshal(map[string]any{"file": string(file), "password": password, "jwk": jwkForKey(key)})
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(path, "testdata/browser-interop.mjs")
	command.Stdin = bytes.NewReader(request)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		t.Fatalf("actual browser worker: %v\n%s", err, stderr.String())
	}
	var response struct {
		File string            `json:"file"`
		JWK  map[string]string `json:"jwk"`
	}
	if err := json.Unmarshal(output, &response); err != nil {
		t.Fatal(err)
	}
	opened, err := walletkey.Open([]byte(response.File), password)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(jwkForKey(opened), response.JWK) {
		t.Fatal("Go opened a different key from the browser-generated original")
	}
}
