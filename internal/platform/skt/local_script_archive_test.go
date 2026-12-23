package skt

import (
	"bytes"
	"os"
	"testing"

	"github.com/movingwoo/wfeature/internal/testlocal"
)

func TestLocalWideInstalledFiles(t *testing.T) {
	path := testlocal.Value(t, "WFEATURE_SKT_SCRIPT_FILES", "a word script with an embedded file table")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	a, err := Open(data)
	if err != nil {
		t.Fatal(err)
	}
	if a.Script == nil || a.Script.Wide == nil || len(a.Script.Wide.Files) != 30 {
		t.Fatal("expected 30 embedded files")
	}
	s := &ScriptSession{archive: a}
	total := 0
	for name, want := range a.Script.Wide.Files {
		got, present, err := s.decodeWideFile(name, nil, false)
		if err != nil || !present || !bytes.Equal(got, want) {
			t.Fatalf("embedded file %q unavailable: %v", name, err)
		}
		total += len(got)
	}
	if total != 2519 {
		t.Fatalf("embedded files contain %d bytes", total)
	}
}
