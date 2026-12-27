package update

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The integration fixture can be staged and run on each host without a shell,
// a compiler invocation, or a prebuilt executable in the repository.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "-version" {
		if _, set := os.LookupEnv("WFEATURE_PHONE_NUMBER"); set {
			fmt.Fprintln(os.Stderr, "version probe inherited the handset setting")
			os.Exit(1)
		}
		version := "0.10.0"
		if stamp, err := os.ReadFile(filepath.Join(filepath.Dir(os.Args[0]), "fixture-version")); err == nil {
			version = string(stamp)
		}
		fmt.Printf("wfeature-server %s (release)\n", version)
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "-update" {
		// Only this fixture process sees the local files as GitHub responses.
		http.DefaultTransport = transport(func(req *http.Request) (*http.Response, error) {
			f, err := os.Open(filepath.Join(os.Getenv("TEST_RELEASE"), filepath.Base(req.URL.Path)))
			if err != nil {
				return nil, err
			}
			return &http.Response{StatusCode: http.StatusOK, Body: f}, nil
		})
		if err := Run(context.Background(), "0.9.9", os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestInstall(t *testing.T) {
	switch runtime.GOOS {
	case "darwin", "linux", "windows":
	default:
		t.Skip("no desktop archive for this system")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	executable, suffix := "wfeature-server", ".tar.gz"
	if runtime.GOOS == "windows" {
		executable, suffix = "wfeature-server.exe", ".zip"
	}
	for _, test := range []struct {
		name, current, next string
		download, changed   bool
		failure             string
	}{
		{"upgrade", "0.9.9", "0.10.0", true, true, ""},
		{"current", "0.10.0", "0.10.0", false, false, ""},
		{"older", "1.0.0", "0.10.0", false, false, ""},
		{"bad checksum", "0.9.9", "0.10.0", true, false, "SHA-256"},
		{"unavailable", "0.9.9", "0.10.0", true, false, "HTTP 404"},
		{"wrong version", "0.9.9", "0.10.1", true, false, "did not report release 0.10.1"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			server := filepath.Join(dir, executable)
			if test.name == "upgrade" {
				t.Setenv("WFEATURE_PHONE_NUMBER", "invalid")
			}
			original := []byte("#!/bin/sh\necho 'wfeature-server " + test.current + " (release)'\n")
			if err := os.WriteFile(server, original, 0o755); err != nil {
				t.Fatal(err)
			}
			for _, item := range []string{"games", "ext", "savedata", "tls"} {
				if err := os.Mkdir(filepath.Join(dir, item), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			data := []string{"games/README.txt", "ext/user", "savedata/save", "tls/key", "accounts.sqlite", "README.txt"}
			for _, item := range data {
				if err := os.WriteFile(filepath.Join(dir, item), []byte("untouched"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			folder := "wfeature-" + test.next + "-" + runtime.GOOS + "-" + runtime.GOARCH
			name := folder + suffix
			var archive []byte
			if test.name == "upgrade" || test.name == "wrong version" {
				archive = makeArchive(t, name, program, folder+"/"+executable)
			}
			manifest := fmt.Sprintf("%x  %s\n", sha256.Sum256(archive), name)
			var fetched bool
			client := &http.Client{Transport: transport(func(req *http.Request) (*http.Response, error) {
				status := http.StatusOK
				var body io.Reader
				switch req.URL.String() {
				case releases + "latest/download/SHA256SUMS":
					body = strings.NewReader(manifest)
				case releases + "download/v" + test.next + "/" + name:
					fetched = true
					body = bytes.NewReader(archive)
					if test.name == "bad checksum" {
						body = strings.NewReader("corrupted")
					}
					if test.name == "unavailable" {
						status = http.StatusNotFound
					}
				default:
					t.Fatalf("unexpected URL %s", req.URL)
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(body)}, nil
			})}
			var log bytes.Buffer
			held, err := lock(server, true)
			if err != nil {
				t.Fatal(err)
			}
			defer held.Close()
			err = install(t.Context(), client, held, test.current, &log)
			if (err != nil) != (test.failure != "") || fetched != test.download {
				t.Fatalf("fetched=%v err=%v, log=%s", fetched, err, &log)
			}
			if err != nil && !strings.Contains(err.Error(), test.failure) {
				t.Fatalf("expected %q in %v", test.failure, err)
			}
			got, err := os.ReadFile(server)
			want := original
			if test.changed {
				want = program
			}
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("wrong installed contents (%d bytes), %v", len(got), err)
			}
			for _, item := range data {
				if got, err := os.ReadFile(filepath.Join(dir, item)); err != nil || string(got) != "untouched" {
					t.Errorf("updater changed %s", item)
				}
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 7 {
				t.Errorf("unexpected installation files %v, %v", entries, err)
			}
		})
	}
}

func TestDownloadBoundsAndRedirects(t *testing.T) {
	client := &http.Client{Transport: transport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("12345")), ContentLength: -1}, nil
	})}
	if _, err := download(context.Background(), client, releases, 4); err == nil {
		t.Fatal("accepted an oversized response without a Content-Length")
	}
	for _, test := range []struct {
		raw string
		ok  bool
	}{
		{releases, true}, {"https://release-assets.githubusercontent.com/file", true},
		{"http://github.com/file", false}, {"https://github.com.example.org/file", false},
		{"https://localhost/file", false},
	} {
		u, err := url.Parse(test.raw)
		if err != nil {
			t.Fatal(err)
		}
		if err := checkRedirect(&http.Request{URL: u}, nil); (err == nil) != test.ok {
			t.Errorf("redirect to %s, err=%v", u, err)
		}
	}
}

func TestPackagedLauncher(t *testing.T) {
	system, launcher, name := runtime.GOOS, "update.sh", "wfeature-server"
	switch system {
	case "darwin":
		system, launcher = "macos", "update.command"
	case "windows":
		launcher, name = "update.bat", "wfeature-server.exe"
	case "linux":
	default:
		t.Skip("no desktop archive for this system")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "installed folder")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fixture-version"), []byte("0.9.9"), 0o600); err != nil {
		t.Fatal(err)
	}
	for from, to := range map[string]string{exe: name, filepath.Join("..", "..", "..", "packaging", system, launcher): launcher} {
		data, err := os.ReadFile(from)
		if err != nil {
			t.Fatal(err)
		}
		if to == "update.bat" {
			data = bytes.ReplaceAll(bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")), []byte("\n"), []byte("\r\n"))
		}
		if err := os.WriteFile(filepath.Join(dir, to), data, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	repo := t.TempDir()
	folder := "wfeature-0.10.0-" + runtime.GOOS + "-" + runtime.GOARCH
	archive := folder + ".tar.gz"
	if system == "windows" {
		archive = folder + ".zip"
	}
	program, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	payload := makeArchive(t, archive, program, folder+"/"+name)
	manifest := fmt.Sprintf("%x  %s\n", sha256.Sum256(payload), archive)
	for path, data := range map[string][]byte{"SHA256SUMS": []byte(manifest), archive: payload} {
		if err := os.WriteFile(filepath.Join(repo, path), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(dir, launcher))
	if system == "windows" {
		cmd = exec.CommandContext(ctx, "cmd.exe", "/d", "/c", launcher)
		cmd.Dir = dir
	}
	cmd.Env = append(os.Environ(), "TEST_RELEASE="+repo, "WFEATURE_PHONE_NUMBER=invalid")
	if out, err := cmd.CombinedOutput(); err != nil || !bytes.Contains(out, []byte("Updated W-Feature to 0.10.0")) {
		t.Fatalf("launcher: %v, %s", err, out)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 3 {
		t.Errorf("launcher left unexpected files %v, %v", entries, err)
	}
}
