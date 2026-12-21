package lgt_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/movingwoo/wfeature/internal/ladder"
	"github.com/movingwoo/wfeature/internal/platform/lgt"
	"github.com/movingwoo/wfeature/internal/testlocal"
)

// localAcceptanceTicks is far enough for a title to get past its notice screen
// and paint something of its own. Reaching gameplay needs scripted input, which
// is what `wfeature runlgt -key` is for; this probe only asks whether every
// local archive still boots and draws.
const localAcceptanceTicks = 60

// TestLocalLGTArchivesBootAndPaint is opt-in because real games are ignored
// local data rather than repository fixtures, and it is the only test here that
// runs a real module. The fixture cannot find a wrong contract — every one that
// was wrong looked right until an archive asked — so this is what keeps the
// corrected ones from drifting back.
//
//	WFEATURE_LGT_ACCEPTANCE=1 go test -run TestLocalLGTArchivesBootAndPaint -v ./internal/platform/lgt
func TestLocalLGTArchivesBootAndPaint(t *testing.T) {
	testlocal.Enabled(t, "WFEATURE_LGT_ACCEPTANCE", "run ignored local LGT archives")
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate LGT acceptance test source")
	}
	directory := filepath.Join(filepath.Dir(source), "..", "..", "..", "var", "games", "lgt")
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatalf("read local LGT game directory: %v", err)
	}
	ran := 0
	for _, entry := range entries {
		if entry.IsDir() || !ladder.VisibleZIP(entry.Name()) {
			continue
		}
		name := entry.Name()
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(directory, name))
			if err != nil {
				t.Fatalf("read archive: %v", err)
			}
			ctx := t.Context()
			session := startLGTLadderSession(t, data, t.TempDir())

			exited := false
			for tick := 0; tick < localAcceptanceTicks; tick++ {
				if err := session.Tick(ctx); err != nil {
					if errors.Is(err, lgt.ErrGuestExited) {
						exited = true
						break
					}
					t.Fatalf("tick %d: %v\n\n%s", tick, err, lgt.FormatSVCTrace(session.SVCTrace()))
				}
			}
			if session.Flushes() == 0 {
				t.Fatal("the title never asked to present a frame")
			}
			if !exited {
				if _, err := wakeBlankFrame(t, session); err != nil {
					t.Fatalf("first frame key: %v", err)
				}
			}
			frame, width, height, _ := session.Frame()
			if width == 0 || height == 0 {
				t.Fatalf("frame is %dx%d", width, height)
			}
			lit := 0
			for offset := 0; offset+3 < len(frame); offset += 4 {
				if frame[offset] != 0 || frame[offset+1] != 0 || frame[offset+2] != 0 {
					lit++
				}
			}
			if lit == 0 {
				t.Fatal("the presented frame is entirely black")
			}
			t.Logf("flushes=%d lit=%d/%d", session.Flushes(), lit, width*height)
		})
		ran++
	}
	if ran == 0 {
		t.Skip("no local LGT archives")
	}
}
