package main

import (
	"fmt"
	"slices"
	"strings"
)

type plan struct {
	commands []string
	evidence []string
}

func (p *plan) review(note string) {
	if !slices.Contains(p.evidence, note) {
		p.evidence = append(p.evidence, note)
	}
}

func planFor(paths []string) plan {
	p := plan{commands: []string{"git diff --check", "git diff --cached --check"}}
	full := len(paths) == 0
	var web, profiles, docs, readme bool
	for _, path := range paths {
		in := func(dir string) bool { return strings.HasPrefix(path, dir+"/") }
		switch {
		case strings.HasSuffix(path, ".md") && !in("internal/licenses"):
			docs = docs || in("docs")
			readme = readme || path == "README.md"
			p.review("Review changed links, anchors and instructions against the current files.")
			continue
		case in("web") && !strings.HasSuffix(path, ".go"):
			web = true
		default:
			// Include unknown files, embedded assets and non-Go fixtures.
			full = true
		}
		if path == "Makefile" || path == "build.sh" || strings.HasPrefix(path, "internal/backend/build_") {
			profiles = true
		}
		if in("internal/jvm") || in("internal/api") {
			p.review("JVM changes need a Java fixture, a Go regression and a packaged J2ME JAR test. See docs/jvm.md and internal/jvm/testdata/README.md.")
		}
		if in("internal/armcore") {
			p.review("Check the affected execution boundary and controls in docs/armcore.md#validation.")
		}
		if in("internal/audio") || strings.HasPrefix(path, "web/audio") {
			p.review("Compare the playback route in docs/testing.md#live-audio-session-acceptance.")
		}
		if in("internal/session") || in("internal/webhost") || in("internal/wsproto") || in("web") {
			p.review("Exercise protocol changes in both internal/webhost and the web/ client. See docs/session.md.")
			p.review("Check the affected browser route in docs/testing.md#browser-and-device-acceptance.")
		}
		if in("internal/platform/compatibility") {
			p.review("Check the exact revision and an unaffected control. See docs/platform-compatibility.md#adding-or-removing-an-exception.")
		}
		if in("mobile") {
			p.review("Check the affected device lifecycle. See docs/mobile.md.")
		}
		if path == "go.mod" || path == "go.sum" || path == "LICENSE" || in("internal/licenses") || in("fonts") {
			p.review("For bundled work verify provenance, notices and internal/licenses tests.")
		}
		if in("internal") && !in("internal/tools") && !in("internal/licenses") &&
			!strings.HasSuffix(path, "_test.go") && !strings.Contains(path, "/testdata/") {
			p.review("For game behavior changes with local archives, run make acceptance and inspect the delta. See docs/testing.md#local-acceptance.")
		}
	}
	if full {
		p.commands = append(p.commands, "gofmt -l cmd fonts internal mobile web", "go vet ./...", "make test", "make test-debug", "go test -race ./internal/...")
	} else if web {
		p.commands = append(p.commands, "make test")
	} else {
		// These tests read the documentation. The broader suites include both.
		if docs {
			p.commands = append(p.commands, "go test ./internal/platform/compatibility")
		}
		if readme {
			p.commands = append(p.commands, "go test ./internal/licenses")
		}
	}
	if profiles {
		p.commands = append(p.commands, "make debug release server server-release")
		p.review("Check the affected behavior in both debug and release builds.")
	}
	return p
}

func (p plan) run(do func(string) error) error {
	for _, command := range p.commands {
		if err := do(command); err != nil {
			return fmt.Errorf("%s: %w", command, err)
		}
	}
	return nil
}
