// Package update installs the desktop server from the project's latest release.
package update

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

const releases = "https://github.com/movingwoo/wfeature/releases/"

type release struct {
	name, version string
	sum           [sha256.Size]byte
}

func parseVersion(text string) (numbers [3]uint64, ok bool) {
	parts := strings.Split(text, ".")
	if len(parts) != len(numbers) {
		return numbers, false
	}
	for i, part := range parts {
		n, err := strconv.ParseUint(part, 10, 32)
		if err != nil || strconv.FormatUint(n, 10) != part {
			return numbers, false
		}
		numbers[i] = n
	}
	return numbers, true
}

// An installed preview can move to the final release of the same version.
func newer(current, next string) bool {
	base, _, preview := strings.Cut(current, "-")
	a, _ := parseVersion(base)
	b, _ := parseVersion(next)
	return slices.Compare(a[:], b[:]) < 0 || preview && a == b
}

// SHA256SUMS is published with the archives. Pin the second request to the
// version in the matching filename, even if another release just went live.
func latest(manifest, system, arch string) (release, error) {
	suffix := "-" + system + "-" + arch + ".tar.gz"
	if system == "windows" {
		suffix = "-" + system + "-" + arch + ".zip"
	}
	var found release
	for line := range strings.Lines(manifest) {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return release{}, errors.New("invalid SHA256SUMS line")
		}
		name := strings.TrimPrefix(fields[1], "*")
		if !strings.HasPrefix(name, "wfeature-") || !strings.HasSuffix(name, suffix) {
			continue
		}
		if found.name != "" {
			return release{}, fmt.Errorf("multiple archives for %s/%s", system, arch)
		}
		version := strings.TrimSuffix(strings.TrimPrefix(name, "wfeature-"), suffix)
		if _, ok := parseVersion(version); !ok {
			return release{}, errors.New("expected a stable release in SHA256SUMS")
		}
		if len(fields[0]) != hex.EncodedLen(len(found.sum)) {
			return release{}, errors.New("invalid SHA-256 length")
		}
		if _, err := hex.Decode(found.sum[:], []byte(fields[0])); err != nil {
			return release{}, fmt.Errorf("invalid SHA-256: %w", err)
		}
		found.name, found.version = name, version
	}
	if found.name == "" {
		return release{}, fmt.Errorf("no release archive for %s/%s", system, arch)
	}
	return found, nil
}
