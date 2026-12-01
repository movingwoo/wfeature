package webhost

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
