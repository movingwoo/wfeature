// Command check plans local validation from changed paths. With -run it also
// executes the automated checks. Paths select checks, never shell commands.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	run := flag.Bool("run", false, "run the automated checks in the plan")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "Usage: go run ./internal/tools/check [-run] [-- file ...]")
		flag.PrintDefaults()
	}
	flag.Parse()
	if err := check(flag.Args(), *run); err != nil {
		fmt.Fprintln(os.Stderr, "check:", err)
		os.Exit(1)
	}
}

func check(paths []string, run bool) error {
	if _, err := os.Stat("go.mod"); err != nil {
		return errors.New("run from the repository root")
	}
	if len(paths) == 0 {
		var err error
		paths, err = changedFiles()
		if err != nil {
			return err
		}
	}
	for i, path := range paths {
		if !filepath.IsLocal(path) {
			return fmt.Errorf("expected a repository-relative path, got %q", path)
		}
		paths[i] = filepath.ToSlash(filepath.Clean(path))
	}
	p := planFor(paths)
	if len(paths) == 0 {
		fmt.Println("No changes visible to Git. Using the standard checks.")
	} else {
		fmt.Println("Number of paths considered", len(paths))
	}
	if run {
		if err := runChecks(p, paths); err != nil {
			return err
		}
		fmt.Println("Automated checks passed.")
	} else {
		for _, command := range p.commands {
			fmt.Println("  " + command)
		}
	}
	p.printEvidence(os.Stdout)
	return nil
}

func (p plan) printEvidence(w io.Writer) {
	if len(p.evidence) == 0 {
		return
	}
	fmt.Fprintln(w, "Separate evidence to review for the affected behavior")
	for _, note := range p.evidence {
		fmt.Fprintln(w, "  "+note)
	}
}

func changedFiles() ([]string, error) {
	// Show both sides of moves, including a move out of a runtime package.
	// NUL delimiters keep spaces, newlines and non-ASCII names intact.
	cmd := exec.Command("git", "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all")
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git status: %w", err)
	}
	var paths []string
	for _, entry := range bytes.Split(out, []byte{0}) {
		if len(entry) > 3 {
			paths = append(paths, string(entry[3:]))
		}
	}
	return paths, nil
}

// Store the transcript outside the source tree that Go walks. Two concurrent
// checks must not overwrite one another's evidence.
func runChecks(p plan, paths []string) error {
	if err := os.MkdirAll("build", 0755); err != nil {
		return err
	}
	log, err := os.CreateTemp("build", "check-*.log")
	if err != nil {
		return err
	}
	fmt.Println("Full output in", log.Name())
	fmt.Fprintln(log, "Started", time.Now().UTC().Format(time.RFC3339))
	if head, err := exec.Command("git", "rev-parse", "--verify", "HEAD").Output(); err == nil {
		fmt.Fprintln(log, "HEAD", strings.TrimSpace(string(head)))
	}
	fmt.Fprintf(log, "Selection paths %q\n", paths)
	p.printEvidence(log)
	err = p.run(func(command string) error {
		fmt.Println("+", command)
		fmt.Fprintln(log, "+", command)
		return execute(command, log)
	})
	if err != nil {
		fmt.Fprintln(log, "FAIL", err)
	} else {
		fmt.Fprintln(log, "PASS automated checks")
	}
	return errors.Join(err, log.Close())
}

func execute(command string, output io.Writer) error {
	args := strings.Fields(command)
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stderr = output
	if args[0] == "gofmt" {
		// gofmt -l exits successfully even when it lists unformatted files.
		out, err := cmd.Output()
		if len(out) != 0 {
			output.Write(out)
			if err == nil {
				return errors.New("gofmt would change files")
			}
		}
		return err
	}
	cmd.Stdout = output
	return cmd.Run()
}
