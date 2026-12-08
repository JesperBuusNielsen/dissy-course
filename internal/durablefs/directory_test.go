package durablefs

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSyncDirectoryAfterEntryChanges(t *testing.T) {
	parent := t.TempDir()
	directory := filepath.Join(parent, "directory with spaces æ")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := SyncDirectory(parent); err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(directory, "original")
	if err := os.WriteFile(original, []byte("test"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SyncDirectory(directory); err != nil {
		t.Fatal(err)
	}
	renamed := filepath.Join(directory, "renamed")
	if err := os.Rename(original, renamed); err != nil {
		t.Fatal(err)
	}
	if err := SyncDirectory(directory); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(renamed); err != nil {
		t.Fatal(err)
	}
	if err := SyncDirectory(directory); err != nil {
		t.Fatal(err)
	}
	// Removing the directory also checks that the native handle was closed.
	if err := os.Remove(directory); err != nil {
		t.Fatal(err)
	}
	if err := SyncDirectory(parent); err != nil {
		t.Fatal(err)
	}
}

func TestSyncDirectoryMissingPathReturnsError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing")
	err := SyncDirectory(path)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("SyncDirectory(%q) = %v, want not-exist error", path, err)
	}
	var pathError *os.PathError
	if !errors.As(err, &pathError) || pathError.Path != path {
		t.Fatalf("SyncDirectory error does not identify %q: %v", path, err)
	}
}
