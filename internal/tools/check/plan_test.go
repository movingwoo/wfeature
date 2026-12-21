package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestPlan(t *testing.T) {
	for _, tt := range []struct {
		path string
		want []string
		skip []string
	}{
		{"docs/session.md", []string{"git diff --check", "go test ./internal/platform/compatibility"}, []string{"make test", "browser"}},
		{"README.md", []string{"go test ./internal/licenses"}, []string{"make test"}},
		{"internal/licenses/THIRD-PARTY-NOTICES.md", []string{"make test", "go vet"}, nil},
		{"web/session.js", []string{"make test", "internal/webhost", "browser"}, []string{"-race"}},
		{"web/app.test.mjs", []string{"make test"}, []string{"-race", "make acceptance"}},
		{"internal/jvm/interpreter.go", []string{"gofmt -l", "make test-debug", "go vet", "-race", "Java fixture", "J2ME", "make acceptance"}, nil},
		{"internal/platform/ktf/client_test.go", []string{"go vet", "make test-debug"}, []string{"make acceptance"}},
		{"internal/platform/compatibility/registry.json", []string{"make acceptance", "platform-compatibility.md"}, nil},
		{"internal/session/session.go", []string{"make test", "internal/webhost", "web/", "make acceptance"}, nil},
		{"internal/backend/build_release.go", []string{"make debug release server server-release"}, nil},
		{"mobile/android/build.sh", []string{"docs/mobile.md", "make test"}, nil},
		{"internal/armcore/core.go", []string{"docs/armcore.md", "make acceptance"}, nil},
		{"internal/tools/check/main.go", []string{"make test-debug"}, []string{"make acceptance"}},
		{"new-package/unknown.file", []string{"make test-debug", "-race", "go vet"}, nil},
	} {
		t.Run(tt.path, func(t *testing.T) {
			p := planFor([]string{tt.path})
			got := strings.Join(p.commands, "\n") + "\n" + strings.Join(p.evidence, "\n")
			for _, s := range tt.want {
				if !strings.Contains(got, s) {
					t.Errorf("missing %q in %s", s, got)
				}
			}
			for _, s := range tt.skip {
				if strings.Contains(got, s) {
					t.Errorf("unexpected %q in %s", s, got)
				}
			}
		})
	}
}

func TestMixedPlan(t *testing.T) {
	p := planFor([]string{"web/session.js", "internal/jvm/a.go", "internal/jvm/b.go", "README.md", "docs/ktf.md", "Makefile"})
	for _, cmd := range []string{"make test", "make test-debug", "make debug release server server-release"} {
		if first := slices.Index(p.commands, cmd); first < 0 || slices.Contains(p.commands[first+1:], cmd) {
			t.Errorf("expected %q once in %q", cmd, p.commands)
		}
	}
	for _, cmd := range p.commands {
		if strings.Contains(cmd, "acceptance") || strings.HasPrefix(cmd, "go test ./internal/") {
			t.Errorf("unexpected additional check: %q", cmd)
		}
	}
	notes := strings.Join(p.evidence, "\n")
	for _, s := range []string{"J2ME", "internal/webhost", "make acceptance"} {
		if strings.Count(notes, s) != 1 {
			t.Errorf("expected %q once in %q", s, notes)
		}
	}
}

func TestCleanTree(t *testing.T) {
	p := planFor(nil)
	if !slices.Contains(p.commands, "make test") || !slices.Contains(p.commands, "make test-debug") {
		t.Fatalf("no standard checks on a clean tree: %v", p.commands)
	}
}

func TestRunStopsOnFailure(t *testing.T) {
	p := plan{commands: []string{"first", "second", "third"}}
	failure := errors.New("failed")
	var ran []string
	err := p.run(func(command string) error {
		ran = append(ran, command)
		if command == "second" {
			return failure
		}
		return nil
	})
	if !errors.Is(err, failure) || !slices.Equal(ran, []string{"first", "second"}) {
		t.Fatalf("ran %v, got %v", ran, err)
	}
}
