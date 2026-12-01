package skt

import (
	"bytes"
	"os"
	"testing"
	"time"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/testlocal"
)

// This installation's ranking editor copies the whole name record on return.
// Its first launch shows a greeting before the main menu.
func TestLocalWideRankingEditor(t *testing.T) {
	path := testlocal.Value(t, "WFEATURE_SKT_SCRIPT_IDENTITY_ARCHIVE", "the registered word-script archive")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	a, err := Open(data)
	if err != nil {
		t.Fatal(err)
	}
	if a.Script == nil || a.Script.Wide == nil {
		t.Fatal("expected a word-script archive")
	}
	saves := t.TempDir()
	for launch, tc := range []struct{ launch, name string }{{"first", "\ud55c\ubcc4"}, {"second", "\ubcc4\ube5b"}} {
		t.Run(tc.launch, func(t *testing.T) {
			framebuffer, err := backend.NewMemoryFramebuffer(a.Script.Width, a.Script.Height)
			if err != nil {
				t.Fatal(err)
			}
			s, err := StartScript(t.Context(), a, ScriptOptions{Framebuffer: framebuffer, SaveStore: backend.NewDirectorySaveStore(saves)})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			wait := func(ticks int) {
				t.Helper()
				for range ticks {
					if _, err := s.Advance(t.Context(), 16*time.Millisecond); err != nil {
						t.Fatal(err)
					}
				}
			}
			press := func(key int32, ticks int) {
				t.Helper()
				if err := s.SendKey(t.Context(), "press", key); err != nil {
					t.Fatal(err)
				}
				wait(1)
				if err := s.SendKey(t.Context(), "release", key); err != nil {
					t.Fatal(err)
				}
				wait(ticks)
			}
			wait(800)
			press(KeyCodeFire, 180)
			if launch == 0 {
				press(KeyCodeFire, 120)
			}
			press('5', 100)
			press('#', 100)
			press(KeyCodeRight, 40)
			press(KeyCodeFire, 100)
			field, err := s.TextInput(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if field.MaxLength != 6 || field.Text != "" {
				t.Fatalf("unexpected ranking editor: %+v", field)
			}
			destination := s.wideEditor.media
			if err := field.Commit(t.Context(), tc.name); err != nil {
				t.Fatal(err)
			}
			encoded, _ := backend.EncodeKSC5601(tc.name)
			record, err := wideMediaSpan(s.wide, destination, 0, 6, false)
			if want := append(encoded, 0, 0); err != nil || !bytes.Equal(record, want) {
				t.Fatalf("guest ranking record = %x, want %x, error %v", record, want, err)
			}
			wait(80)
			if s.wideEditor != nil || s.Exited() {
				t.Fatal("ranking confirmation did not resume")
			}
		})
	}
}
