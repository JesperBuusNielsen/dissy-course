// Package durablefs contains the platform-specific filesystem operations shared
// by checkpoint storage and certificate-key storage.
package durablefs

import "os"

// SyncDirectory asks the operating system to flush a directory's metadata.
// Errors are returned rather than weakening persistence by skipping the flush.
// Windows uses a writable native directory handle; that path is experimental
// and has not been validated against power failure across Windows filesystems.
func SyncDirectory(path string) error {
	if err := syncDirectory(path); err != nil {
		return &os.PathError{Op: "sync directory", Path: path, Err: err}
	}
	return nil
}
