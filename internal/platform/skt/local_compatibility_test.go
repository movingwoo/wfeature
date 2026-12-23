package skt

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/movingwoo/wfeature/internal/testlocal"
)

// The compatibility registry's fixes are tested on authored fixtures beside
// each fix. The tests in this file check an entry against the original archive
// it recognizes, which stays local: each reads an absolute archive path from
// its own environment variable.

func TestLocalCompactHandsets(t *testing.T) {
	paths := testlocal.Value(t, "WFEATURE_SKT_COMPACT_ARCHIVES", "the local compact handset archives")
	checkLocalHandsets(t, paths, 128, 160)
}

func TestLocalFixedHandset(t *testing.T) {
	path := testlocal.Value(t, "WFEATURE_SKT_FIXED_HANDSET", "the local 176 by 178 class set")
	checkLocalHandsets(t, path, 176, 178)
}

func TestLocalHandset128x146(t *testing.T) {
	path := testlocal.Value(t, "WFEATURE_SKT_HANDSET_128X146", "the local 128 by 146 class set")
	checkLocalHandsets(t, path, 128, 146)
}

func TestLocalHandset176x220(t *testing.T) {
	path := testlocal.Value(t, "WFEATURE_SKT_HANDSET_176X220", "the local 176 by 220 class set")
	checkLocalHandsets(t, path, 176, 220)
}

func TestLocalCompactScript(t *testing.T) {
	path := testlocal.Value(t, "WFEATURE_SKT_SCRIPT_120X146", "the local 120 by 146 script")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	a, err := Open(data)
	if err != nil {
		t.Fatal(err)
	}
	if a.Script == nil || a.Script.Width != 120 || a.Script.Height != 146 {
		t.Fatal("expected a 120 by 146 script display")
	}
	if !a.wideMirrorEdge() {
		t.Fatal("missing mirrored edge convention")
	}
	a.scriptDigest = ""
	if a.wideMirrorEdge() {
		t.Fatal("unknown script retained the mirrored edge convention")
	}
}

func TestLocalTimerResult(t *testing.T) {
	path := testlocal.Value(t, "WFEATURE_SKT_TIMER_RESULT", "the local Clet with a boolean timer result")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	a, err := OpenNative(data)
	if err != nil {
		t.Fatal(err)
	}
	if !a.Executable.TimerReturnsOne() {
		t.Fatal("missing timer convention")
	}
	a.Executable.Digest[0] ^= 1
	if a.Executable.TimerReturnsOne() {
		t.Fatal("unknown executable retained the timer convention")
	}
}

func checkLocalHandsets(t *testing.T, paths string, width, height int) {
	t.Helper()
	for _, path := range strings.Split(paths, string(os.PathListSeparator)) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		archive, err := Open(data)
		if err != nil {
			t.Fatal(err)
		}
		archive.Descriptor.Name = "Renamed"
		if w, h, ok := PackagedScreen(archive); !ok || w != width || h != height {
			t.Fatalf("packaged screen = %dx%d, %t", w, h, ok)
		}
		for name, original := range archive.Entries {
			if strings.HasSuffix(name, ".class") {
				archive.Entries[name] = append(bytes.Clone(original), 0)
				break
			}
		}
		if _, _, ok := PackagedScreen(archive); ok {
			t.Fatal("changed class set retained the compact handset")
		}
	}
}

// The real archive stays local. This also proves that changing any class
// disables the exception without relying on a title or container filename.
func TestLocalClipCompatibilityArchive(t *testing.T) {
	path := testlocal.Value(t, "WFEATURE_SKT_CLIP_ARCHIVE", "the reported local archive")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := Open(data)
	if err != nil {
		t.Fatal(err)
	}
	if !archive.classSetFixes().inclusiveSetClip {
		t.Fatalf("unrecognized code digest: %s", archive.clipCodeDigest())
	}
	archive.Descriptor.Name = "Renamed Archive"
	if !archive.classSetFixes().inclusiveSetClip {
		t.Fatal("display name changed compatibility")
	}
	for name, data := range archive.Entries {
		if !strings.HasSuffix(name, ".class") {
			continue
		}
		changed := append([]byte(nil), data...)
		changed[len(changed)-1] ^= 1
		archive.Entries[name] = changed
		if archive.classSetFixes().inclusiveSetClip {
			t.Fatalf("changed class %q retained compatibility", name)
		}
		archive.Entries[name] = data
	}
}

func TestLocalResumeCompatibilityFingerprints(t *testing.T) {
	paths := testlocal.Value(t, "WFEATURE_SKT_RESUME_ARCHIVES", "original local archives")
	for _, path := range strings.Split(paths, string(os.PathListSeparator)) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		archive, err := Open(data)
		if err != nil {
			t.Fatal(err)
		}
		if !archive.classSetFixes().resumeWithoutStart {
			t.Fatal("recognized class set lost its resume correction")
		}
		for name, original := range archive.Entries {
			if !strings.HasSuffix(name, ".class") {
				continue
			}
			archive.Entries[name] = append(bytes.Clone(original), 0)
			if archive.classSetFixes().resumeWithoutStart {
				t.Fatal("changed class set received the resume correction")
			}
			archive.Entries[name] = original
		}
	}
}

// The class sets resumed through startApp, their finished thread started
// again, are the original archives' and no changed copy of them.
func TestLocalResumeThroughStartFingerprints(t *testing.T) {
	paths := testlocal.Value(t, "WFEATURE_SKT_RESUME_THROUGH_START_ARCHIVES", "original local archives")
	for _, path := range strings.Split(paths, string(os.PathListSeparator)) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		archive, err := Open(data)
		if err != nil {
			t.Fatal(err)
		}
		if !archive.classSetFixes().resumeThroughStart {
			t.Fatalf("%s: recognized class set is not resumed through startApp", path)
		}
		for name, original := range archive.Entries {
			if !strings.HasSuffix(name, ".class") {
				continue
			}
			archive.Entries[name] = append(bytes.Clone(original), 0)
			if archive.classSetFixes().resumeThroughStart {
				t.Fatalf("%s: changed class set is resumed through startApp", path)
			}
			archive.Entries[name] = original
		}
	}
}

func TestLocalTutorialCompatibilityFingerprint(t *testing.T) {
	path := testlocal.Value(t, "WFEATURE_SKT_TUTORIAL_ARCHIVE", "an original local archive")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := Open(data)
	if err != nil {
		t.Fatal(err)
	}
	original := bytes.Clone(archive.Entries["f.class"])
	if len(prepareTutorialCompatibility(archive, archive.classSetFixes())) != 1 {
		t.Fatal("original revision not adapted")
	}
	if !bytes.Equal(original, archive.Entries["f.class"]) {
		t.Fatal("original archive changed")
	}
	archive.Entries["extra.class"] = []byte("changed class set")
	if len(prepareTutorialCompatibility(archive, archive.classSetFixes())) != 0 {
		t.Fatal("changed revision adapted")
	}
}

func TestLocalWorkerIdleFingerprints(t *testing.T) {
	for _, tc := range []struct {
		name, variable string
		mapWorker      bool
	}{
		{"map", "WFEATURE_SKT_IDLE_MAP_ARCHIVE", true},
		{"save-list", "WFEATURE_SKT_IDLE_LIST_ARCHIVE", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, err := os.ReadFile(testlocal.Value(t, tc.variable, "the local SKT worker archive"))
			if err != nil {
				t.Fatal(err)
			}
			archive, err := Open(data)
			if err != nil {
				t.Fatal(err)
			}
			fixes := archive.classSetFixes()
			if fixes.mapYieldWait != tc.mapWorker || fixes.saveListYieldWait == tc.mapWorker {
				t.Fatal("class set does not select its worker")
			}
			for name, class := range archive.Entries {
				if strings.HasSuffix(name, ".class") {
					archive.Entries[name] = append(bytes.Clone(class), 0)
					break
				}
			}
			fixes = archive.classSetFixes()
			if fixes.mapYieldWait || fixes.saveListYieldWait {
				t.Fatal("changed class set still selects an idle worker")
			}
		})
	}
}
