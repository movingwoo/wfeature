//go:build linux || darwin

package update

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
)

// Each server holds a shared lock until its drain finishes. Lock the executable
// itself so a moved folder, a custom port or a Unix socket needs no state file.
func lock(path string, exclusive bool) (*os.File, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	mode := syscall.LOCK_SH
	if exclusive {
		mode = syscall.LOCK_EX
	}
	for {
		err = syscall.Flock(int(f.Fd()), mode|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errBusy
		}
		// Only an unsupported flock makes updates impossible for every
		// account. A permission or resource failure may affect just this run.
		if !exclusive && (errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.EOPNOTSUPP) || errors.Is(err, syscall.ENOSYS)) {
			return nil, nil
		}
		return nil, err
	}
	return f, nil
}

func openInstalled() (*os.File, error) {
	path, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if (runtime.GOOS != "linux" && runtime.GOOS != "darwin") || filepath.Base(path) != "wfeature-server" {
		return nil, errors.New("run update from the extracted desktop release folder")
	}
	return lock(path, true)
}
