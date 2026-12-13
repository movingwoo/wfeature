package lgt_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/ladder"
	"github.com/movingwoo/wfeature/internal/platform/detect"
	"github.com/movingwoo/wfeature/internal/platform/ktf"
	"github.com/movingwoo/wfeature/internal/platform/lgt"
	"github.com/movingwoo/wfeature/internal/platform/skt"
	"github.com/movingwoo/wfeature/internal/session"
)

// The same playability rungs cover the two execution engines in LGT packages.
type lgtLadderSession interface {
	Tick(context.Context) error
	Frame() ([]byte, int, int, bool)
	FrameDigest() uint64
	Flushes() uint64
	SendKey(bool, uint32)
	SVCTrace() []lgt.SVCCall
}

func startLGTLadderSession(t *testing.T, data []byte, saves string) lgtLadderSession {
	t.Helper()
	if detect.IsEZJavaArchive(data) {
		game, err := session.Start(t.Context(), data, session.Options{SaveStore: backend.NewDirectorySaveStore(saves)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(game.Close)
		return &ezJavaLadderSession{Session: game, t: t}
	}
	game, err := lgt.StartSession(t.Context(), data, lgt.SessionOptions{SaveRoot: saves, TraceSVC: 16})
	if errors.Is(err, lgt.ErrDataOnlyArchive) {
		t.Skip(err)
	}
	if errors.Is(err, lgt.ErrJavaAppUnsupported) {
		t.Skip("LGT Java app outside the ELF runtime")
	}
	if err != nil {
		var failure *lgt.StartFailure
		if errors.As(err, &failure) && len(failure.Trace) > 0 {
			t.Fatalf("start: %v\n\n%s", err, lgt.FormatSVCTrace(failure.Trace))
		}
		t.Fatal(err)
	}
	t.Cleanup(func() { game.Close(context.Background()) })
	return game
}

type ezJavaLadderSession struct {
	*session.Session
	t *testing.T
}

func (game *ezJavaLadderSession) Tick(ctx context.Context) error {
	progress, err := game.Session.Tick(ctx, 0)
	if progress.Exited || errors.Is(err, session.ErrExited) {
		return lgt.ErrGuestExited
	}
	time.Sleep(progress.Wait)
	return err
}

func (game *ezJavaLadderSession) FrameDigest() uint64 {
	frame, _, _, _ := game.Frame()
	return ladder.Digest(frame)
}

func (game *ezJavaLadderSession) SendKey(pressed bool, code uint32) {
	game.t.Helper()
	for _, name := range localLadderKeys {
		wipiKey, _ := ktf.KeyCodeByName(name)
		if code != uint32(wipiKey) {
			continue
		}
		deviceKey, ok := skt.KeyCodeByName(name)
		if !ok {
			game.t.Fatalf("unknown MIDP key %q", name)
		}
		action := session.KeyRelease
		if pressed {
			action = session.KeyPress
		}
		if err := game.Session.SendKey(game.t.Context(), action, deviceKey); err != nil {
			game.t.Fatal(err)
		}
		return
	}
	game.t.Fatalf("unknown probe key %d", int32(code))
}

func (*ezJavaLadderSession) SVCTrace() []lgt.SVCCall { return nil }
