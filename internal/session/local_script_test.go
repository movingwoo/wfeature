package session

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"image"
	"maps"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/testlocal"
)

func openLocalWideStage(t *testing.T, saves string) (*Session, []byte) {
	t.Helper()
	path := testlocal.Value(t, "WFEATURE_SKT_WIDE_STAGE", "the word-script archive with the packaged stage save")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Start(t.Context(), data, Options{SaveStore: backend.NewDirectorySaveStore(saves)})
	if err != nil {
		t.Fatal(err)
	}
	if s.sktScript() == nil {
		s.Close()
		t.Fatal("expected an SGS session")
	}
	return s, data
}

func localWideStageKeys(inputs map[int]int32) map[int]int32 {
	keys := map[int]int32{800: -5, 1056: -5, 1127: -5, 1193: -5, 1259: -5, 1350: -5}
	maps.Copy(keys, inputs)
	return keys
}

func advanceLocalWideStage(t *testing.T, s *Session, keys map[int]int32, tick int) {
	t.Helper()
	if key, ok := keys[tick-1]; ok {
		if err := s.SendKey(t.Context(), KeyRelease, key); err != nil {
			t.Fatal(err)
		}
	}
	if key, ok := keys[tick]; ok {
		if err := s.SendKey(t.Context(), KeyPress, key); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.sktScript().Advance(t.Context(), 16*time.Millisecond); err != nil {
		t.Fatalf("tick %d: %v", tick, err)
	}
}

// Run one fresh installation session. Ticks in captures count completed 16 ms
// passes. Each keypad press is released before the following pass.
func runLocalWideStage(t *testing.T, saves string, inputs map[int]int32, captures ...int) map[int][]byte {
	t.Helper()
	s, _ := openLocalWideStage(t, saves)
	defer s.Close()
	keys := localWideStageKeys(inputs)
	frames := make(map[int][]byte, len(captures))
	for tick := range slices.Max(captures) {
		advanceLocalWideStage(t, s, keys, tick)
		if !slices.Contains(captures, tick+1) {
			continue
		}
		rgba, w, h, ok := s.Frame()
		if !ok || w != 240 || h != 320 || len(rgba) != 4*w*h {
			t.Fatalf("tick %d: missing handset frame", tick)
		}
		frames[tick+1] = rgba
	}
	return frames
}

func TestLocalWideScriptStage(t *testing.T) {
	idle := runLocalWideStage(t, t.TempDir(), nil, 1000, 1100, 1861)
	// Check each menu before advancing to the timed input.
	for tick, want := range map[int]string{
		1000: "db3047c02e2765b36d2a97231f9fa406e2b00064b0329c9b1c2b0adab6ba2646",
		1100: "3f50214591180cf3f8609ae76e659625ea81f48b256601bc94e4f782b1603f8d",
	} {
		header := binary.LittleEndian.AppendUint64(nil, 240)
		header = binary.LittleEndian.AppendUint64(header, 320)
		if got := fmt.Sprintf("%x", sha256.Sum256(append(header, idle[tick]...))); got != want {
			t.Fatalf("tick %d: menu digest %s", tick, got)
		}
	}
	input := runLocalWideStage(t, t.TempDir(), map[int]int32{1850: '5'}, 1861)
	if bytes.Equal(idle[1861], input[1861]) {
		t.Fatal("numeric input did not change the obstacle drawn in the stage")
	}
}

func TestLocalWideScriptStageProgress(t *testing.T) {
	// Select each drawing with the keypad as its corresponding obstacle
	// scrolls into view. OK on the results page advances to the next stage.
	inputs := map[int]int32{
		1871: '1', 1984: '3', 2097: '2', 2202: '2', 2307: '3', 2364: '1',
		2445: '1', 2486: '2', 2535: '5', 2640: '5', 2745: '5', 2858: '3',
		2899: '4', 3012: '4', 3085: '1', 3150: '5', 3191: '5', 3224: '4',
		3265: '2', 3330: '2', 3355: '2', 3428: '4', 3477: '4', 3526: '5',
		3695: '5', 3760: '5', 3785: '5', 3874: '2', 3923: '2', 3964: '4',
		3989: '4', 4650: -5,
	}
	saves := t.TempDir()
	cleared := runLocalWideStage(t, saves, inputs, 4650, 4780)
	reopened := runLocalWideStage(t, saves, nil, 1240, 1510)

	// Scores, audio indicators and character animation vary independently.
	// Compare the rendered headings for the result, map and resumed gameplay.
	const mapHeading = "9b573f109fdcae95227e4647ebe24d08c5ee26bc53b118a416c3219575d6615f"
	for _, check := range []struct {
		name   string
		frame  []byte
		region image.Rectangle
		want   string
	}{
		{"third stage result", cleared[4650], image.Rect(0, 0, 240, 40), "73afc7ebdd26c9d1cf52b4bde6db50cc94dba448b1b28c9694e635812a9cc24d"},
		{"fourth stage map", cleared[4780], image.Rect(0, 0, 65, 20), mapHeading},
		{"reopened map", reopened[1240], image.Rect(0, 0, 65, 20), mapHeading},
		{"fourth stage in play", reopened[1510], image.Rect(55, 118, 178, 157), "3b19f20e896f81781137f904351693a7a5ba617f178ddab0c9d74219a2a486f8"},
	} {
		hash := sha256.New()
		r := check.region
		for y := r.Min.Y; y < r.Max.Y; y++ {
			hash.Write(check.frame[4*(240*y+r.Min.X) : 4*(240*y+r.Max.X)])
		}
		if got := fmt.Sprintf("%x", hash.Sum(nil)); got != check.want {
			t.Errorf("%s: got %s, want %s", check.name, got, check.want)
		}
	}
}

// The timer polls the last key event. Each press lasts only one 16 ms step,
// including the presses that reach the match and start scrolling its backdrop.
func TestLocalWideScriptSlots(t *testing.T) {
	data, err := os.ReadFile(testlocal.Value(t, "WFEATURE_SKT_WIDE_SLOTS", "the word script with parallel slot arrays"))
	if err != nil {
		t.Fatal(err)
	}
	store, err := backend.NewMemorySaveStore(nil)
	if err != nil {
		t.Fatal(err)
	}
	keys := map[int]int32{330: -5, 450: -5, 550: '1', 660: '1', 900: -5, 1000: -5}
	moves := []int32{-4, -4, '1', '3', '1', '7', '9', -4, '1', '1', '3', '5', '6', '8'}
	for tick := 1370; tick < 2400; tick += 25 {
		keys[tick] = moves[(tick/25)%len(moves)]
	}
	// Character selection, the first exchange and the scrolling playfield.
	frames := map[int]string{
		800:  "d799e138a851abbbf3dd1371e91aa390af66c6a0fa98fdf9dfb3affae72f5659",
		1500: "280e00edaa7a893e4645339eb296bb0db603b18bbb1f7ae6859802e7f9f4de18",
		2400: "fcd680baa81b05e533e831d2adca198b8aa04a124f4f8c36e180b5aeda010565",
	}
	for _, phase := range []string{"first", "second"} {
		t.Run(phase, func(t *testing.T) {
			s, err := Start(t.Context(), data, Options{SaveStore: store})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			for tick := 0; tick <= 2400; tick++ {
				advanceLocalWideStage(t, s, keys, tick)
				if want, check := frames[tick]; check {
					rgba, w, h, ok := s.Frame()
					if !ok || w != 176 || h != 180 || fmt.Sprintf("%x", sha256.Sum256(rgba)) != want {
						t.Fatalf("tick %d: frame %dx%d %x", tick, w, h, sha256.Sum256(rgba))
					}
				}
			}
		})
	}
}

func TestLocalWideScriptMapSave(t *testing.T) {
	path := testlocal.Value(t, "WFEATURE_SKT_WIDE_MAP", "the installed word-script archive with a world map")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	store, err := backend.NewMemorySaveStore(nil)
	if err != nil {
		t.Fatal(err)
	}
	// Compare the shore at the recorded coordinates, excluding animated water and the ship.
	checkSailing := func(s *Session) {
		t.Helper()
		frame, w, h, ok := s.Frame()
		if !ok || w != 176 || h != 201 {
			t.Fatalf("handset frame = %dx%d, available %t", w, h, ok)
		}
		hash := sha256.New()
		for y := 49; y < 72; y++ {
			hash.Write(frame[4*(y*w+56) : 4*(y*w+96)])
		}
		if got := fmt.Sprintf("%x", hash.Sum(nil)); got != "7d33ceff86cca465535727ad41cbe3dce7ce2d96726f4524d1bfc7e1575148f8" {
			t.Fatalf("shore at the saved coordinates = %s", got)
		}
	}
	play := func(keys map[int]int32, checkTick, end int) {
		t.Helper()
		s, err := Start(t.Context(), data, Options{SaveStore: store})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		for tick := range end {
			if tick == checkTick {
				checkSailing(s)
			}
			if key, ok := keys[tick-3]; ok {
				if err := s.SendKey(t.Context(), KeyRelease, key); err != nil {
					t.Fatal(err)
				}
			}
			if key, ok := keys[tick]; ok {
				if err := s.SendKey(t.Context(), KeyPress, key); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.sktScript().Advance(t.Context(), 16*time.Millisecond); err != nil {
				t.Fatalf("tick %d: %v", tick, err)
			}
		}
	}
	// Skip the introductions, depart, steer and accept the ordinary save prompt.
	keys := map[int]int32{180: -5, 243: -5, 326: '5', 389: '#', 427: '#',
		964: -4, 991: -2, 1018: '*', 1056: -5}
	for _, tick := range []int{480, 613, 746, 879} {
		keys[tick], keys[tick+19], keys[tick+32] = -5, -4, -5
		if tick != 879 {
			keys[tick+85] = '#'
		}
	}
	play(keys, 1018, 1109)
	if record, ok := store.LoadSave("files/save.dat"); !ok || len(record) != 1336 {
		t.Fatalf("saved position record size = %d, present %t", len(record), ok)
	}
	// A new session selecting Continue returns to the same coordinates.
	play(map[int]int32{180: -5, 243: -4, 276: -5, 349: '5'}, 432, 433)
}

func TestLocalWideScriptStageCheckpoint(t *testing.T) {
	s, archive := openLocalWideStage(t, t.TempDir())
	defer s.Close()
	const checkpointTick = 1845
	keys := localWideStageKeys(map[int]int32{1850: '5'})
	for tick := range checkpointTick {
		advanceLocalWideStage(t, s, keys, tick)
	}
	savedFrame, _, _, ok := s.Frame()
	if !ok || !s.Running() {
		t.Fatal("stage not running")
	}
	slot, err := s.CaptureCheckpoint(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	replay := func() [][]byte {
		t.Helper()
		var frames [][]byte
		for tick := checkpointTick; tick < 1880; tick++ {
			advanceLocalWideStage(t, s, keys, tick)
			if tick == 1850 || tick == 1860 || tick == 1879 {
				frame, _, _, ok := s.Frame()
				if !ok || !s.Running() {
					t.Fatalf("stage stopped at tick %d", tick)
				}
				frames = append(frames, frame)
			}
		}
		return frames
	}
	want := replay()
	if bytes.Equal(savedFrame, want[len(want)-1]) {
		t.Fatal("stage did not advance before quickload")
	}
	if err := s.LoadCheckpoint(t.Context(), archive, slot); err != nil {
		t.Fatal(err)
	}
	frame, _, _, ok := s.Frame()
	if !ok || !bytes.Equal(savedFrame, frame) {
		t.Fatal("quickload did not return to the saved stage frame")
	}
	for i, got := range replay() {
		if !bytes.Equal(got, want[i]) {
			t.Fatalf("replayed stage frame %d differs", i)
		}
	}
	if _, err := s.CaptureCheckpoint(t.Context()); err != nil {
		t.Fatalf("second quicksave after replay: %v", err)
	}
}

// TestLocalScriptInstallIdentity starts the registered word-script archive,
// from the absolute path in WFEATURE_SKT_SCRIPT_IDENTITY_ARCHIVE, on an empty
// save root. With compatibility disabled the script stops on its notice and
// the screen never changes. On the implicit handset the same presses move
// through its menus, and a quickload returns to the saved screen with the
// session's policy unchanged.
func TestLocalScriptInstallIdentity(t *testing.T) {
	path := testlocal.Value(t, "WFEATURE_SKT_SCRIPT_IDENTITY_ARCHIVE", "the registered word-script archive")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	original := bytes.Clone(data)
	launch := func(disabled bool, ticks int) (*Session, int) {
		t.Helper()
		s, err := Start(t.Context(), data, Options{SaveStore: backend.NewDirectorySaveStore(t.TempDir()), DisableAuthentication: disabled})
		if err != nil {
			t.Fatal(err)
		}
		if s.sktScript() == nil {
			s.Close()
			t.Fatal("expected an SGS session")
		}
		screens := make(map[[32]byte]bool)
		for tick := range ticks {
			switch tick % 150 {
			case 100:
				if err := s.SendKey(t.Context(), KeyPress, -5); err != nil {
					t.Fatal(err)
				}
			case 103:
				if err := s.SendKey(t.Context(), KeyRelease, -5); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.sktScript().Advance(t.Context(), 16*time.Millisecond); err != nil {
				t.Fatalf("tick %d: %v", tick, err)
			}
			if rgba, _, _, ok := s.Frame(); ok {
				screens[sha256.Sum256(rgba)] = true
			}
		}
		return s, len(screens)
	}
	refused, screens := launch(true, 600)
	if status := refused.Authentication(); status != backend.AuthenticationOff || screens != 1 {
		t.Errorf("disabled: status %s with %d screens", status, screens)
	}
	refused.Close()

	s, screens := launch(false, 600)
	defer s.Close()
	if status := s.Authentication(); status != backend.AuthenticationSKTScriptInstall || screens < 4 {
		t.Fatalf("implicit handset: status %s with %d screens", status, screens)
	}
	saved, _, _, ok := s.Frame()
	if !ok || !s.Running() {
		t.Fatal("the script is not running")
	}
	slot, err := s.CaptureCheckpoint(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SendKey(t.Context(), KeyPress, -5); err != nil {
		t.Fatal(err)
	}
	if err := s.SendKey(t.Context(), KeyRelease, -5); err != nil {
		t.Fatal(err)
	}
	for range 120 {
		if _, err := s.sktScript().Advance(t.Context(), 16*time.Millisecond); err != nil {
			t.Fatal(err)
		}
	}
	if moved, _, _, _ := s.Frame(); bytes.Equal(moved, saved) {
		t.Fatal("the screen did not change after the quicksave")
	}
	if err := s.LoadCheckpoint(t.Context(), data, slot); err != nil {
		t.Fatal(err)
	}
	if restored, _, _, ok := s.Frame(); !ok || !bytes.Equal(restored, saved) {
		t.Fatal("quickload did not return to the saved screen")
	}
	if status := s.Authentication(); status != backend.AuthenticationSKTScriptInstall {
		t.Fatalf("restored session reports %s", status)
	}
	// The slot was taken with the accepted copy. A session that selects the
	// packaged image restores it with the copy it was taken with, and a slot
	// taken with the packaged image restores on the implicit handset.
	packaged, _ := launch(true, 1)
	defer packaged.Close()
	if err := packaged.LoadCheckpoint(t.Context(), data, slot); err != nil {
		t.Fatalf("the implicit handset's slot under disabled compatibility: %v", err)
	}
	if restored, _, _, ok := packaged.Frame(); !ok || !bytes.Equal(restored, saved) {
		t.Fatal("the implicit handset's slot did not return to its screen under disabled compatibility")
	}
	if status := packaged.Authentication(); status != backend.AuthenticationOff {
		t.Fatalf("a session with compatibility disabled reports %s", status)
	}
	refusedSlot, err := refusedCheckpoint(t, data, launch)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.LoadCheckpoint(t.Context(), data, refusedSlot); err != nil {
		t.Fatalf("a slot taken with the packaged image on the implicit handset: %v", err)
	}
	if status := s.Authentication(); status != backend.AuthenticationGuestManaged {
		t.Fatalf("a slot restored with the packaged image reports %s", status)
	}
	if !bytes.Equal(data, original) {
		t.Fatal("original archive changed")
	}
}

// refusedCheckpoint is a slot taken by a session that runs the packaged image.
func refusedCheckpoint(t *testing.T, data []byte, launch func(bool, int) (*Session, int)) ([]byte, error) {
	t.Helper()
	s, _ := launch(true, 300)
	defer s.Close()
	return s.CaptureCheckpoint(t.Context())
}
