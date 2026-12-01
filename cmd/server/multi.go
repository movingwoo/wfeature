package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"github.com/movingwoo/wfeature/internal/webhost"
)

// A new database may not exist yet. Resolve its existing ancestors as well so
// a configured library or development shell cannot serve it through an alias.
func resolvedLocation(name string) (string, error) {
	// Anchor relative names before evaluating links: the working directory
	// itself may be reached through a link. Keep any ".." components intact.
	if name != "" && filepath.VolumeName(name) == "" && !os.IsPathSeparator(name[0]) {
		cwd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		name = cwd + string(os.PathSeparator) + name
	}
	for len(name) > len(filepath.VolumeName(name))+1 && os.IsPathSeparator(name[len(name)-1]) {
		name = name[:len(name)-1]
	}
	resolved, err := filepath.EvalSymlinks(name)
	if err == nil {
		return filepath.Abs(resolved)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	// A dangling link is an existing entry. Opening SQLite would follow it
	// and create a different file from the missing name checked here.
	if _, statErr := os.Lstat(name); statErr == nil {
		return "", fmt.Errorf("cannot resolve dangling link %q: %w", name, err)
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return "", statErr
	}
	// Split without cleaning: an existing link before ".." can change
	// which parent the missing component will be created in.
	dir, base := filepath.Split(name)
	if dir == name {
		return "", err
	}
	if dir == "" {
		dir = "."
	}
	parent, err := resolvedLocation(dir)
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, base), nil
}

func accountDatabasePath(root, webRoot, gameRoot, addedRoot, saveRoot, tlsRoot string) (string, error) {
	database, err := resolvedLocation(filepath.Join(root, "accounts.sqlite"))
	if err != nil {
		return "", err
	}
	// SQLite's Unix VFS needs room for the rollback journal in its 512-byte path limit.
	const maxUnixPath = 512 - len("-journal")
	if runtime.GOOS != "windows" && len(database) > maxUnixPath {
		return "", fmt.Errorf("shorten the installation path to keep the resolved accounts.sqlite path within %d bytes (currently %d)", maxUnixPath, len(database))
	}
	personal, users, err := webhost.SharedSaveRoots(saveRoot)
	if err != nil {
		return "", err
	}
	// Renewal replaces key.pem in its directory, even when the previous key was a link.
	keyPath := filepath.Join(tlsRoot, keyFile)
	keyDirectory, err := resolvedLocation(filepath.Dir(keyPath))
	if err != nil {
		return "", err
	}
	keyTarget, err := resolvedLocation(keyPath)
	if err != nil {
		return "", err
	}
	// The two archive flags may designate the same library, and a custom
	// KTF save directory may already be one of the platform roots.
	type location struct{ kind, path string }
	checked := []location{{"account store", database}}
	for _, group := range []struct {
		kind          string
		paths         []string
		servesKeyFile bool
	}{
		{"public web directory", []string{webRoot}, true},
		{"game archive directory", []string{gameRoot, addedRoot}, false},
		{"personal save directory", personal, true},
		{"per-account save directory", []string{users}, true},
	} {
		previous := checked
		for _, name := range group.paths {
			if name == "" {
				continue
			}
			path, err := resolvedLocation(name)
			if err != nil {
				return "", err
			}
			if group.servesKeyFile && (containsPath(path, keyTarget) || containsPath(path, keyDirectory)) {
				return "", fmt.Errorf("TLS private key %q overlaps %s %q", keyPath, group.kind, path)
			}
			for _, other := range previous {
				if containsPath(other.path, path) || containsPath(path, other.path) {
					return "", fmt.Errorf("%s %q overlaps %s %q", group.kind, path, other.kind, other.path)
				}
			}
			checked = append(checked, location{group.kind, path})
		}
	}
	return database, nil
}

// Some volumes preserve the spelling of a path but ignore its case. Compare
// existing directory identities too before exposing a configurable file tree.
func containsPath(dir, path string) bool {
	for ancestor := path; ; ancestor = filepath.Dir(ancestor) {
		if sameLocation(dir, ancestor) {
			return true
		}
		if filepath.Dir(ancestor) == ancestor {
			return false
		}
	}
}

// The containing directory and child can both be absent at startup. Treat
// unresolved components alike when a case- or normalization-insensitive volume
// could give them one name. As soon as both paths exist, their identities tell
// apart genuinely distinct directories on a case-sensitive volume.
func sameLocation(left, right string) bool {
	for left != right {
		a, aErr := os.Stat(left)
		b, bErr := os.Stat(right)
		if aErr == nil && bErr == nil {
			return os.SameFile(a, b)
		}
		if !errors.Is(aErr, os.ErrNotExist) || !errors.Is(bErr, os.ErrNotExist) {
			return false
		}
		if foldedBase(left) != foldedBase(right) {
			return false
		}
		parentLeft, parentRight := filepath.Dir(left), filepath.Dir(right)
		if parentLeft == left || parentRight == right {
			return false
		}
		left, right = parentLeft, parentRight
	}
	return true
}

func foldedBase(path string) string {
	return norm.NFD.String(cases.Fold().String(norm.NFD.String(filepath.Base(path))))
}
