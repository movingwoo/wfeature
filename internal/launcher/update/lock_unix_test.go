//go:build linux || darwin

package update

import (
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestServerAndUpdateCannotOverlap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wfeature-server")
	if err := os.WriteFile(path, []byte("installed"), 0o755); err != nil {
		t.Fatal(err)
	}
	first, err := lock(path, false)
	if err != nil {
		t.Fatal(err)
	}
	second, err := lock(path, false)
	if err != nil {
		t.Fatalf("independent servers must be allowed: %v", err)
	}
	first.Close()
	if f, err := lock(path, true); err == nil {
		f.Close()
		t.Fatal("updater accepted a running server")
	}
	second.Close()
	held, err := lock(path, true)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	for _, update := range []bool{false, true} {
		if f, err := lock(path, update); err == nil {
			f.Close()
			t.Errorf("server or second updater during update (update=%v)", update)
		}
	}
}

// Exercise HoldServer through the path the OS reports, including aliases.
func TestHoldServerExecutable(t *testing.T) {
	if path := os.Getenv("TEST_HOLD_SERVER"); path != "" {
		held, err := HoldServer()
		if os.Getenv("TEST_EXECUTE_ONLY") == "1" {
			if !errors.Is(err, os.ErrPermission) {
				t.Fatalf("expected a permission error, got %v", err)
			}
			return
		}
		if err != nil || held == nil {
			t.Fatalf("missing shared lock: %v", err)
		}
		defer held.Close()
		if other, err := lock(path, true); !errors.Is(err, errBusy) {
			if other != nil {
				other.Close()
			}
			t.Fatalf("updater could lock a running server: %v", err)
		}
		return
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "wfeature-server")
	program, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, program, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(t *testing.T, name string, executeOnly bool) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), name, "-test.run=^TestHoldServerExecutable$")
		cmd.Env = append(os.Environ(), "TEST_HOLD_SERVER="+path)
		if executeOnly {
			cmd.Env = append(cmd.Env, "TEST_EXECUTE_ONLY=1")
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v, %s", name, err, out)
		}
	}
	t.Run("regular", func(t *testing.T) { run(t, path, false) })
	t.Run("alias", func(t *testing.T) {
		alias := filepath.Join(dir, "wf")
		if err := os.Symlink(path, alias); err != nil {
			t.Fatal(err)
		}
		run(t, alias, false)
	})
	t.Run("case", func(t *testing.T) {
		alias := filepath.Join(dir, "WFEATURE-SERVER")
		if _, err := os.Stat(alias); os.IsNotExist(err) {
			if err := os.Link(path, alias); err != nil {
				t.Fatal(err)
			}
		}
		run(t, alias, false)
	})
	t.Run("execute-only", func(t *testing.T) {
		if err := os.Chmod(path, 0o111); err != nil {
			t.Fatal(err)
		}
		if f, err := os.Open(path); err == nil {
			f.Close()
			t.Skip("this account can read execute-only files")
		}
		run(t, path, true)
	})
}

func TestReplacedServerBeforeLock(t *testing.T) {
	// The old process still remembers 0.9.9 but its path now holds 0.11.0.
	server := filepath.Join(t.TempDir(), "wfeature-server")
	if err := os.WriteFile(server, []byte("#!/bin/sh\necho 'wfeature-server 0.11.0 (release)'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	held, err := lock(server, true)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	client := &http.Client{Transport: transport(func(*http.Request) (*http.Response, error) {
		t.Fatal("stale updater reached the network")
		return nil, nil
	})}
	err = install(t.Context(), client, held, "0.9.9", io.Discard)
	if err == nil || !strings.Contains(err.Error(), "installed server") {
		t.Fatalf("expected a changed installation error, got %v", err)
	}
}

func TestStagedPermissionsIgnoreUmask(t *testing.T) {
	const folder = "wfeature-1.2.3-linux-amd64"
	next := release{name: folder + ".tar.gz", version: "1.2.3"}
	data := makeArchive(t, next.name, []byte("#!/bin/sh\necho 'wfeature-server 1.2.3 (release)'\n"), folder+"/wfeature-server")
	path := filepath.Join(t.TempDir(), "wfeature-server")
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)
	if err := stage(t.Context(), path, 0o755, next, data); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o755 {
		t.Fatalf("staged mode %04o, want 0755", got)
	}
}
