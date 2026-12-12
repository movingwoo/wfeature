package session

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/platform/ktf"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
	"github.com/movingwoo/wfeature/internal/testlocal"
)

// localKTFNativeArchive finds the earlier KTF package in the ignored local
// game directory. Real games are not in Git, so this is opt-in.
func localKTFNativeArchive(t *testing.T) []byte {
	t.Helper()
	testlocal.Enabled(t, "WFEATURE_KTF_NATIVE_ACCEPTANCE", "run the ignored local KTF native package")
	entries, err := os.ReadDir(filepath.Join("..", "..", "var", "games", "ktf"))
	if err != nil {
		t.Skipf("read the local KTF game directory: %v", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".zip" {
			continue
		}
		data, err := os.ReadFile(filepath.Join("..", "..", "var", "games", "ktf", entry.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", entry.Name(), err)
		}
		if ktf.IsNativeArchive(data) {
			return data
		}
	}
	t.Skip("no local KTF native package present")
	return nil
}

func TestLocalKTFNativeAutomaticScreen(t *testing.T) {
	for _, tc := range []struct {
		name, variable string
		width, height  int
	}{
		{"120x160", "WFEATURE_KTF_NATIVE_120_SCREEN", 120, 160},
		{"176x220", "WFEATURE_KTF_NATIVE_176_SCREEN", 176, 220},
		{"240x320", "WFEATURE_KTF_NATIVE_DEFAULT_SCREEN", 240, 320},
	} {
		t.Run(tc.name, func(t *testing.T) {
			paths := testlocal.Value(t, tc.variable, "the BREW archive paths for this handset")
			for index, path := range filepath.SplitList(paths) {
				t.Run(strconv.Itoa(index+1), func(t *testing.T) {
					checkLocalKTFNativeScreen(t, path, tc.width, tc.height)
				})
			}
		})
	}
}

func checkLocalKTFNativeScreen(t *testing.T, path string, width, height int) {
	t.Helper()
	archive, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	summary, err := Inspect(archive)
	if err != nil {
		t.Fatal(err)
	}
	if summary.ScreenWidth != width || summary.ScreenHeight != height {
		t.Errorf("automatic handset in the picker = %dx%d, want %dx%d", summary.ScreenWidth, summary.ScreenHeight, width, height)
	}
	for _, tc := range []struct {
		name         string
		options      Options
		wantW, wantH int
	}{
		{"automatic", Options{}, width, height},
		{"explicit", Options{Width: 240, Height: 320}, 240, 320},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Start(t.Context(), archive, tc.options)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if w, h := s.Screen(); w != tc.wantW || h != tc.wantH {
				t.Errorf("session handset = %dx%d, want %dx%d", w, h, tc.wantW, tc.wantH)
			}
		})
	}
}

// The carrier's earlier download package reaches a Host through the same four
// moves as everything else, and this is where that is checked: a Host has no
// switch of its own, so a package the shared layer does not carry is a package
// no Host can run.
func TestLocalEarlierKTFPackageIsOnePlatformNeutralSession(t *testing.T) {
	archive := localKTFNativeArchive(t)
	summary, err := Inspect(archive)
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if summary.Platform != "ktf" {
		t.Fatalf("platform = %q, want ktf — it is the same vendor in an earlier package", summary.Platform)
	}
	if summary.Name == "" || summary.SaveOwner == "" {
		t.Fatalf("summary = %+v, want a name and a save owner", summary)
	}

	started, err := Start(context.Background(), archive, Options{})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer started.Close()
	if !started.Running() {
		t.Fatal("the session is not running after a successful start")
	}
	if width, height := started.Screen(); width != summary.ScreenWidth || height != summary.ScreenHeight {
		t.Errorf("screen = %dx%d, inspect reported %dx%d", width, height, summary.ScreenWidth, summary.ScreenHeight)
	}

	// The title paces itself, so a tick answers with what is left of the
	// interval it asked for. Ticking for that long and no longer is what a
	// Host does with the answer.
	painted := false
	for round := 0; round < 400 && !painted; round++ {
		progress, err := started.Tick(context.Background(), 0)
		if err != nil {
			t.Fatalf("tick %d: %v", round, err)
		}
		if progress.Flushes > 0 {
			painted = true
		}
	}
	if !painted {
		t.Fatal("the title ended no frame")
	}
	frame, width, height, ok := started.Frame()
	if !ok || width != DefaultWidth || height != DefaultHeight || len(frame) != width*height*4 {
		t.Fatalf("frame = %d bytes at %dx%d (%v), want a full handset screen", len(frame), width, height, ok)
	}
	if elapsed, ok := started.GuestElapsed(); !ok || elapsed <= 0 {
		t.Errorf("guest elapsed = %v (%v), want time to have passed", elapsed, ok)
	}
	// A key runs guest code, and the shared vocabulary is what a Host sends.
	for _, action := range []string{KeyPress, KeyRelease} {
		if err := started.SendKey(context.Background(), action, 148); err != nil {
			t.Fatalf("send %s: %v", action, err)
		}
	}
}

func TestLocalKTFNativeCharacterName(t *testing.T) {
	data, err := os.ReadFile(testlocal.Value(t, "WFEATURE_KTF_NATIVE_NAME_ARCHIVE", "the local BREW character-name archive"))
	if err != nil {
		t.Fatal(err)
	}
	store := backend.NewDirectorySaveStore(t.TempDir())
	ctx := t.Context()
	options := Options{SaveStore: store, Clock: wipicrt.NewManualClock(time.Time{})}
	s, err := Start(ctx, data, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	step := func(n int) {
		t.Helper()
		for range n {
			s.SkipToNextDeadline()
			if _, err := s.Tick(ctx, 0); err != nil {
				t.Fatal(err)
			}
		}
	}
	key := func(code int32) {
		t.Helper()
		if err := s.SendKey(ctx, KeyPress, code); err != nil {
			t.Fatal(err)
		}
		step(3)
		if err := s.SendKey(ctx, KeyRelease, code); err != nil {
			t.Fatal(err)
		}
		step(60)
	}
	step(180)
	const selectKey = 148
	for range 3 {
		if _, err := s.TextInput(ctx); !errors.Is(err, backend.ErrNoTextInput) {
			t.Fatalf("editor before character selection: %v", err)
		}
		key(selectKey)
	}
	edit, err := s.TextInput(ctx)
	if err != nil || edit.Text != "" || edit.MaxLength != 6 {
		t.Fatalf("character-name field = %+v, %v", edit, err)
	}
	before := s.Flushes()
	key('2')
	if s.Flushes() == before {
		t.Fatal("keypad edit did not publish a frame")
	}
	if err := edit.Commit(ctx, "old"); !errors.Is(err, backend.ErrTextInputChanged) {
		t.Fatalf("edit after keypad input: %v", err)
	}
	edit, err = s.TextInput(ctx)
	if err != nil || edit.Text != "2" {
		t.Fatalf("field after keypad input = %+v, %v", edit, err)
	}
	const name = "\ud55c\ubcc4"
	before = s.Flushes()
	if err := edit.Commit(ctx, name); err != nil {
		t.Fatal(err)
	}
	if s.Flushes() == before {
		t.Fatal("Host edit did not publish a frame")
	}
	slot, err := s.CaptureCheckpoint(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = RestoreCheckpoint(ctx, data, slot, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	edit, err = s.TextInput(ctx)
	if err != nil || edit.Text != name {
		t.Fatalf("field after quick load = %+v, %v", edit, err)
	}
	key(selectKey)
	if _, err := s.TextInput(ctx); !errors.Is(err, backend.ErrNoTextInput) {
		t.Fatalf("editor after guest confirmation: %v", err)
	}
	for range 2 {
		key(selectKey)
	}
	s.Close()
	entries, err := store.SnapshotSaves()
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := backend.EncodeKSC5601(name)
	for _, entry := range entries {
		if bytes.Contains(entry.Data, encoded) {
			return
		}
	}
	t.Fatal("accepted name missing from the guest save")
}
