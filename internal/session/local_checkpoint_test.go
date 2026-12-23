package session

import (
	"os"
	"testing"
	"time"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
	"github.com/movingwoo/wfeature/internal/testlocal"
)

func TestLocalAutomaticCheckpointScreen(t *testing.T) {
	for _, tc := range []struct {
		env           string
		width, height int
	}{
		{"WFEATURE_SKT_FIXED_HANDSET", 176, 178},
		{"WFEATURE_SKT_HANDSET_176X220", 176, 220},
		{"WFEATURE_KTF_CENTERED_HANDSET", 120, 160},
	} {
		t.Run(tc.env, func(t *testing.T) {
			data, err := os.ReadFile(testlocal.Value(t, tc.env, "the local fixed-layout archive"))
			if err != nil {
				t.Fatal(err)
			}
			// The previous automatic handset recorded a 240 by 320 display.
			options := Options{SaveStore: backend.NewDirectorySaveStore(t.TempDir()), Width: 240, Height: 320}
			if tc.width == 120 {
				options.Clock = wipicrt.NewManualClock(time.Time{})
			}
			s, err := Start(t.Context(), data, options)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			saved, err := s.CaptureCheckpoint(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			for _, auto := range []bool{false, true} {
				w, h := 240, 320
				if auto {
					options.Width, options.Height = 0, 0
					w, h = tc.width, tc.height
				}
				live, err := RestoreCheckpoint(t.Context(), data, saved, options)
				if err != nil {
					t.Fatal(err)
				}
				defer live.Close()
				if gotW, gotH := live.Screen(); gotW != w || gotH != h {
					t.Fatalf("automatic=%t: restored %dx%d, want %dx%d", auto, gotW, gotH, w, h)
				}
				again, err := live.CaptureCheckpoint(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				if err := live.LoadCheckpoint(t.Context(), data, again); err != nil {
					t.Fatal(err)
				}
				if gotW, gotH := live.Screen(); gotW != w || gotH != h {
					t.Fatalf("second load changed size to %dx%d", gotW, gotH)
				}
			}
		})
	}
}
