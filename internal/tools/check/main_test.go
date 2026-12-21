package main

import (
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func TestChangedFiles(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, name := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	write(".gitignore", "ignored/\n")
	write("old.go", "staged")
	git("add", ".gitignore", "old.go")
	if err := os.Remove("old.go"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll("web", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll("ignored", 0700); err != nil {
		t.Fatal(err)
	}
	write("web/a b.js", "new")
	write("ignored/main.go", "local only")
	got, err := changedFiles()
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	if want := []string{".gitignore", "old.go", "web/a b.js"}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestFormatCheckFailsWithoutEditing(t *testing.T) {
	t.Chdir(t.TempDir())
	const src = "package test\nfunc example(){}\n"
	if err := os.WriteFile("example.go", []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	if err := execute("gofmt -l example.go", io.Discard); err == nil {
		t.Fatal("unformatted file passed")
	}
	if got, err := os.ReadFile("example.go"); err != nil || string(got) != src {
		t.Fatalf("format check changed source: %q, %v", got, err)
	}
}

func TestPathOutsideRepository(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("go.mod", []byte("module example\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := check([]string{"../other"}, false); err == nil {
		t.Fatal("accepted a path outside the repository")
	}
}

func TestRunLog(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, tt := range []struct {
		command string
		marker  string
	}{
		{"go version", "PASS"},
		{"go version missing-file", "FAIL"},
	} {
		p := plan{commands: []string{tt.command}}
		err := runChecks(p, []string{"source file.go"})
		if (err != nil) != (tt.marker == "FAIL") {
			t.Fatalf("run %q: %v", tt.command, err)
		}
	}
	files, err := os.ReadDir("build")
	if err != nil || len(files) != 2 {
		t.Fatalf("expected two separate logs: %v, %v", files, err)
	}
	for _, file := range files {
		data, err := os.ReadFile("build/" + file.Name())
		if err != nil {
			t.Fatal(err)
		}
		log := string(data)
		if !strings.Contains(log, "source file.go") || !strings.Contains(log, "+ go version") {
			t.Errorf("missing inputs or command in %q", log)
		}
		if strings.Contains(log, "missing-file") {
			if !strings.Contains(log, "FAIL") || strings.Contains(log, "PASS") {
				t.Errorf("misreported failure in %q", log)
			}
		} else if !strings.Contains(log, "go version go") || !strings.Contains(log, "PASS") {
			t.Errorf("missing output or result in %q", log)
		}
	}
}
