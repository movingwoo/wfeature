package update

import (
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// Windows already protects a running image. Ask for write access without
// writing anything and exclude concurrent updaters until the final rename.
func lock(path string, exclusive bool) (*os.File, error) {
	if !exclusive {
		return nil, nil
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

// update.bat runs a private copy. An old copy left behind after an interrupted
// run must never apply its version comparison to a different installation.
func checkCopy(installed *os.File, copyPath string) error {
	f, err := os.Open(copyPath)
	if err != nil {
		return err
	}
	defer f.Close()
	hash := func(file *os.File) ([sha256.Size]byte, error) {
		h := sha256.New()
		n, err := io.Copy(h, io.LimitReader(file, maxServer+1))
		if n > maxServer {
			return [sha256.Size]byte{}, errors.New("installed server too large")
		}
		return [sha256.Size]byte(h.Sum(nil)), err
	}
	current, err := hash(installed)
	if err != nil {
		return err
	}
	copySum, err := hash(f)
	if err != nil {
		return err
	}
	if current != copySum {
		return errors.New("server changed, run update.bat again")
	}
	return nil
}

func openInstalled() (*os.File, error) {
	path, err := os.Executable()
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	if filepath.Base(path) != "update.exe" || !strings.HasPrefix(filepath.Base(dir), ".wfeature-update-") {
		return nil, errors.New("run update.bat in the extracted release folder")
	}
	f, err := lock(filepath.Join(filepath.Dir(dir), "wfeature-server.exe"), true)
	if err != nil {
		return nil, err
	}
	if err := checkCopy(f, path); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
