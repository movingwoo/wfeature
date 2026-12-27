//go:build !linux && !darwin && !windows

package update

import "os"

func lock(path string, exclusive bool) (*os.File, error) {
	return nil, os.ErrInvalid
}

func openInstalled() (*os.File, error) { return nil, os.ErrInvalid }
