package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"strings"
)

const (
	maxEntries = 128
	maxServer  = 96 << 20
	maxTar     = 128 << 20
)

// The caller supplies the destination. No archive path ever becomes a path on
// disk, including the games/ tree and the scripts that shipped with the server.
func extract(data []byte, name string, dst io.Writer) error {
	found := false
	copyServer := func(src io.Reader, size uint64) error {
		if found || size == 0 || size > maxServer {
			return errors.New("duplicate, empty or oversized server")
		}
		found = true
		n, err := io.Copy(dst, io.LimitReader(src, int64(size)+1))
		if err != nil {
			return err
		}
		if n != int64(size) {
			return errors.New("server size differs from archive header")
		}
		return nil
	}
	if folder, ok := strings.CutSuffix(name, ".zip"); ok {
		z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return err
		}
		if len(z.File) > maxEntries {
			return errors.New("too many zip entries")
		}
		for _, f := range z.File {
			if f.Name != folder+"/wfeature-server.exe" {
				continue
			}
			if !f.Mode().IsRegular() {
				return errors.New("server is not a regular file")
			}
			r, err := f.Open()
			if err != nil {
				return err
			}
			err = copyServer(r, f.UncompressedSize64)
			r.Close()
			if err != nil {
				return err
			}
		}
	} else {
		gz, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return err
		}
		defer gz.Close()
		// Bound even the entries tar.Next discards while looking for the server.
		limited := &io.LimitedReader{R: gz, N: maxTar + 1}
		tr := tar.NewReader(limited)
		want := strings.TrimSuffix(name, ".tar.gz") + "/wfeature-server"
		for i := 0; ; i++ {
			h, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
			if i >= maxEntries {
				return errors.New("too many tar entries")
			}
			if h.Name != want {
				continue
			}
			if h.Typeflag != tar.TypeReg {
				return errors.New("server is not a regular file")
			}
			if err := copyServer(tr, uint64(h.Size)); err != nil {
				return err
			}
		}
		if _, err := io.Copy(io.Discard, limited); err != nil {
			return err
		}
		if limited.N == 0 {
			return errors.New("expanded tar archive is too large")
		}
	}
	if !found {
		return errors.New("release archive is missing the server")
	}
	return nil
}
