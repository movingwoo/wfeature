package skt_test

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/ladder"
	"github.com/movingwoo/wfeature/internal/platform/skt"
	"github.com/movingwoo/wfeature/internal/testlocal"
)

// localAcceptanceTicks is far enough for a title to get past a vendor logo and
// paint something of its own. A tick here is real time — a MIDlet's threads
// sleep against the wall clock and there is no guest clock to multiply — so
// this is about five seconds per archive, and the archives run in parallel.
const localAcceptanceTicks = 300

// TestLocalSKTArchivesBootAndPaint is opt-in because real games are ignored
// local data rather than repository fixtures. The fixture JAR cannot find a
// wrong contract — it is written against what this runtime already believes —
// and the corpus is where every contract that was wrong here came from: a
// static method declared as an instance one, a resource name resolved through
// the wrong package, an image format missing half its header. This is what
// keeps the corrected ones from drifting back.
//
//	WFEATURE_SKT_ACCEPTANCE=1 go test -run TestLocalSKTArchivesBootAndPaint -v ./internal/platform/skt
func TestLocalSKTArchivesBootAndPaint(t *testing.T) {
	testlocal.Enabled(t, "WFEATURE_SKT_ACCEPTANCE", "run ignored local SKT archives")
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate SKT acceptance test source")
	}
	directory := filepath.Join(filepath.Dir(source), "..", "..", "..", "var", "games", "skt")
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatalf("read local SKT game directory: %v", err)
	}
	ran := 0
	for _, entry := range entries {
		if entry.IsDir() || !ladder.VisibleZIP(entry.Name()) {
			continue
		}
		name := entry.Name()
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			data, err := os.ReadFile(filepath.Join(directory, name))
			if err != nil {
				t.Fatalf("read archive: %v", err)
			}
			// Start the matching runtime with a private save directory.
			title := startProbeTitle(t, data)
			defer title.close()

			for tick := 0; tick < localAcceptanceTicks; tick++ {
				if title.ended() != "" {
					break
				}
				if err := title.tick(); err != nil {
					t.Fatalf("tick %d: %v", tick, err)
				}
				time.Sleep(16 * time.Millisecond)
			}
			if why := title.ended(); strings.Contains(why, "in error") {
				t.Fatal(why)
			}

			frame, _ := title.presented()
			lit := 0
			for offset := 0; offset+3 < len(frame.RGBA); offset += 4 {
				if frame.RGBA[offset] != 0 || frame.RGBA[offset+1] != 0 || frame.RGBA[offset+2] != 0 {
					lit++
				}
			}
			if lit == 0 {
				t.Fatal("the presented frame is entirely black")
			}
			t.Logf("lit=%d/%d", lit, frame.Width*frame.Height)
		})
		ran++
	}
	if ran == 0 {
		t.Skip("no local SKT archives")
	}
}

// TestLocalSKTArchiveSoundsDecode is the decoder's net against real data, and
// it is opt-in for the same reason as the probe above.
//
// A sound that will not decode is invisible from a frame: the title runs, the
// screen is right, and the only difference is silence — which is how this
// platform went its whole life without emitting a note. So the question is
// asked of every sound in every archive directly rather than through a run:
// does it decode, does it carry anything, and does what it carries reach a
// sink. Every one of the local corpus's sounds passes all three today, so a
// refusal here is a regression rather than a gap.
//
//	WFEATURE_SKT_ACCEPTANCE=1 go test -run TestLocalSKTArchiveSoundsDecode -v ./internal/platform/skt
func TestLocalSKTArchiveSoundsDecode(t *testing.T) {
	testlocal.Enabled(t, "WFEATURE_SKT_ACCEPTANCE", "read ignored local SKT archives")
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate SKT acceptance test source")
	}
	directory := filepath.Join(filepath.Dir(source), "..", "..", "..", "var", "games", "skt")
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatalf("read local SKT game directory: %v", err)
	}
	// One subtest per archive, so a refusal names the archive it came from
	// rather than a count at the end of a log. `make acceptance` writes that
	// down; see internal/tools/acceptance.
	sounds, withMIDI, withWave := 0, 0, 0
	for _, entry := range entries {
		if entry.IsDir() || !ladder.VisibleZIP(entry.Name()) {
			continue
		}
		t.Run(entry.Name(), func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(directory, entry.Name()))
			if err != nil {
				t.Fatalf("read archive: %v", err)
			}
			archive, err := skt.Open(data)
			if err != nil {
				t.Skipf("the archive does not open: %v", err)
			}
			carried := 0
			checkSound := func(name string, body []byte) {
				carried++
				sounds++
				sink := backend.NewRecordingSink(nil)
				audio := backend.NewAudio(sink)
				handle, err := audio.Load(body)
				if err != nil {
					t.Errorf("%s: %v", name, err)
					return
				}
				length, known := audio.Length(handle)
				if !known || length <= 0 {
					t.Errorf("%s: decoded to nothing", name)
					return
				}
				if err := audio.Play(handle, 0, false); err != nil {
					t.Errorf("%s: play: %v", name, err)
					return
				}
				audio.Advance(length + time.Second)
				messages, samples := sink.Summary()
				switch {
				case messages > 0 && samples > 0:
					withMIDI++
					withWave++
				case messages > 0:
					withMIDI++
				case samples > 0:
					withWave++
				default:
					t.Errorf("%s: %v of sound reached the sink as nothing", name, length)
				}
			}
			for name, body := range archive.Entries {
				if len(body) >= 4 && string(body[:4]) == "MMMD" {
					checkSound(name, body)
				}
			}
			if archive.Script != nil {
				for i, resource := range archive.Script.Resources {
					if resource.Kind != 2 || len(resource.Data) == 0 {
						continue
					}
					name := fmt.Sprintf("SGS sound %d", i)
					if len(resource.Data) < 2 {
						t.Errorf("%s: missing wrapper", name)
						continue
					}
					body := resource.Data[2:]
					if archive.Script.Wide != nil {
						// Wide media records may contain alignment padding after the song.
						if len(body) < 8 || string(body[:4]) != "MMMD" ||
							uint64(binary.BigEndian.Uint32(body[4:8])) > uint64(len(body)-8) {
							t.Errorf("%s: invalid sized SMAF resource", name)
							continue
						}
						body = body[:8+int(binary.BigEndian.Uint32(body[4:8]))]
					}
					checkSound(name, body)
				}
			}
			if carried == 0 {
				t.Skip("the archive carries no sound")
			}
			t.Logf("%d sounds decoded", carried)
		})
	}
	if sounds == 0 {
		t.Skip("no local SKT archive carries a sound")
	}
	t.Logf("%d sounds decoded: %d carry MIDI, %d carry sampled audio", sounds, withMIDI, withWave)
}
