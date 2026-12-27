package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"os"
	"strings"
	"testing"
)

func makeArchive(t *testing.T, name string, payload []byte, paths ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	if strings.HasSuffix(name, ".zip") {
		w := zip.NewWriter(&b)
		for _, path := range paths {
			h := &zip.FileHeader{Name: path, Method: zip.Deflate}
			if payload == nil {
				h.SetMode(os.ModeSymlink | 0o755)
			}
			f, err := w.CreateHeader(h)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.Write(payload); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
	} else {
		gz := gzip.NewWriter(&b)
		w := tar.NewWriter(gz)
		for _, path := range paths {
			h := &tar.Header{Name: path, Size: int64(len(payload)), Mode: 0o755}
			if payload == nil {
				h.Typeflag, h.Linkname = tar.TypeSymlink, "../other"
			}
			if err := w.WriteHeader(h); err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write(payload); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return b.Bytes()
}

func TestExtractOnlyTheExactServer(t *testing.T) {
	for _, test := range []struct{ folder, suffix, binary string }{
		{"wfeature-1.0.0-darwin-arm64", ".tar.gz", "wfeature-server"},
		{"wfeature-1.0.0-linux-amd64", ".tar.gz", "wfeature-server"},
		{"wfeature-1.0.0-windows-amd64", ".zip", "wfeature-server.exe"},
	} {
		name := test.folder + test.suffix
		server := test.folder + "/" + test.binary
		payload := []byte("executable")
		mixed := makeArchive(t, name, payload, test.folder+"/README.txt", server, test.folder+"/games/README.txt")
		var out bytes.Buffer
		if err := extract(mixed, name, &out); err != nil || !bytes.Equal(out.Bytes(), payload) {
			t.Fatalf("%s: got %q, %v", name, out.Bytes(), err)
		}
		for why, data := range map[string][]byte{
			"duplicate":       makeArchive(t, name, payload, server, server),
			"traversal":       makeArchive(t, name, payload, "../"+server),
			"wrong directory": makeArchive(t, name, payload, "other/"+test.binary),
			"link":            makeArchive(t, name, nil, server),
			"empty":           makeArchive(t, name, []byte{}, server),
			"truncated":       mixed[:len(mixed)/2],
		} {
			out.Reset()
			if err := extract(data, name, &out); err == nil {
				t.Errorf("%s: accepted %s", name, why)
			}
		}
	}
}
