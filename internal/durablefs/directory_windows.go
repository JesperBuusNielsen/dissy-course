package durablefs

import (
	"errors"

	"golang.org/x/sys/windows"
)

func syncDirectory(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	// Go's os.Open provides read access, but FlushFileBuffers needs write
	// access. BACKUP_SEMANTICS permits opening a directory; it does not bypass
	// normal access checks or require backup privileges here.
	directory, err := windows.CreateFile(name,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return err
	}
	return errors.Join(windows.FlushFileBuffers(directory), windows.CloseHandle(directory))
}
