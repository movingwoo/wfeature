package webhost

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestPersonalArchiveOpensOnlyRegularFiles(t *testing.T) {
	root := t.TempDir()
	server := newTestServer(t, Options{GameRoot: root})
	const content = "archive bytes"
	if err := os.WriteFile(filepath.Join(root, "file.zip"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "folder.zip"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, target string
		regular      bool
	}{
		{"file.zip", "", true}, {"folder.zip", "", false},
		{"file-link.zip", "file.zip", true}, {"folder-link.zip", "folder.zip", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(root, tc.name)
			if tc.target != "" {
				if err := os.Symlink(filepath.Join(root, tc.target), path); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
			}
			if !tc.regular {
				file, err := server.openArchive(path)
				if file != nil {
					file.Close()
				}
				if !errors.Is(err, errNotAGame) {
					t.Fatalf("openArchive returned %v for a directory", err)
				}
			}
			archive := "games/" + tc.name
			data, _, err := server.readGameArchive(archive)
			if tc.regular && (err != nil || string(data) != content) || !tc.regular && err == nil {
				t.Fatalf("session read returned %q, %v", data, err)
			}
			wantStatus := http.StatusNotFound
			if tc.regular {
				wantStatus = http.StatusOK
			}
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				response := httptest.NewRecorder()
				server.ServeHTTP(response, httptest.NewRequest(method, "/"+archive, nil))
				if response.Code != wantStatus {
					t.Errorf("%s status = %d, want %d", method, response.Code, wantStatus)
				}
			}
		})
	}
}

func TestSharedGameListCompression(t *testing.T) {
	s, _ := sharedHost(t)
	for i := 0; i < 48; i++ {
		if err := os.WriteFile(filepath.Join(s.gameRoot, fmt.Sprintf("sample-%d.jar", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	cookie := signIn(t, s, "register", "sample")
	list := func(method, encoding string, signedIn bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "https://shared.example/games.json", nil)
		req.Header.Set("Accept-Encoding", encoding)
		if signedIn {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		return w
	}
	if w := list("GET", "gzip", false); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous list status %d", w.Code)
	}
	plain := list("GET", "identity", true).Body.Bytes()
	if len(plain) < minCompressed || bytes.Contains(plain, []byte("private.zip")) {
		t.Fatalf("unexpected shared listing of %d bytes", len(plain))
	}
	for _, encoding := range []string{"br, gzip", "gzip;q=0", "identity", ""} {
		get := list("GET", encoding, true)
		head := list("HEAD", encoding, true)
		for _, w := range []*httptest.ResponseRecorder{get, head} {
			h := w.Header()
			if w.Code != 200 || h.Get("Cache-Control") != "no-store" || h.Get("Vary") != "Accept-Encoding" || h.Get("ETag") != "" || h.Get("Content-Length") != strconv.Itoa(get.Body.Len()) || (h.Get("Content-Encoding") == "gzip") != (encoding == "br, gzip") {
				t.Fatalf("encoding %q, status %d, headers %v", encoding, w.Code, h)
			}
		}
		if head.Body.Len() != 0 {
			t.Fatal("HEAD returned a body")
		}
		body := get.Body.Bytes()
		if encoding == "br, gzip" {
			if len(body) >= len(plain) {
				t.Fatal("listing did not shrink")
			}
			r, err := gzip.NewReader(bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			body, err = io.ReadAll(io.LimitReader(r, int64(len(plain)+1)))
			if err != nil {
				t.Fatal(err)
			}
			r.Close()
		}
		if !bytes.Equal(body, plain) {
			t.Fatalf("different games for %q", encoding)
		}
	}
}
