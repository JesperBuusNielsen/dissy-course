package wallet

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
)

// Export copies the very same browser app used by Handler. Only its initial
// edge address differs; no server state or signing keys enter this bundle.
func Export(directory, edgeURL string) error {
	endpoint, err := url.Parse(edgeURL)
	if err != nil || endpoint.Scheme != "https" || endpoint.Host == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return fmt.Errorf("wallet export: expected an HTTPS edge URL")
	}
	static, err := fs.Sub(assets, "static")
	if err != nil {
		return err
	}
	if err := fs.WalkDir(static, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		destination := filepath.Join(directory, filepath.FromSlash(path))
		if entry.IsDir() {
			return os.MkdirAll(destination, 0755)
		}
		data, err := fs.ReadFile(static, path)
		if err != nil {
			return err
		}
		return os.WriteFile(destination, data, 0644)
	}); err != nil {
		return err
	}
	config, err := json.Marshal(map[string]string{"edgeURL": edgeURL})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(directory, "config.json"), config, 0644)
}
