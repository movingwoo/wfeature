package ktf

import (
	"context"
	"fmt"
	"image"
	"image/draw"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/movingwoo/wfeature/internal/armcore"
	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/cheat"
	"github.com/movingwoo/wfeature/internal/platform/detect"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
)

// NativeSession drives one game from the earlier KTF package the way a Host
// wants to hold it: start it, tick it, take the frame, send it keys.
//
// It is a different shape underneath from the descriptor package's Session and
// the same shape on the outside, because what a Host does with a game does not
// depend on which generation of the carrier's download package it came in.
// The differences that remain are two:
//
//   - The title owns its own pace. It hands the platform an interval and a
//     function at the end of its start-up, so a tick here is "run the frame if
//     it is due" rather than "run a service round".
//   - There is no descriptor, so the game's identity comes out of the module
//     information file: its name for a label and its application number for
//     the directory its saves belong in.
type NativeSession struct {
	run             sync.Mutex
	archiveIdentity [32]byte
	options         NativeSessionOptions
	Archive         *NativeArchive
	Client          *NativeClient
	platform        *NativePlatform
	// clock is the title's own clock, which a speed setting moves faster or
	// slower than the Host's; source is the Host's, which is what a probe
	// jumps and what a deadline has to be expressed on to be waited for.
	clock   wipicrt.Clock
	source  wipicrt.Clock
	started time.Time
	logger  *slog.Logger

	cheat        *cheat.Session
	cheatConsole *cheat.Console
}

// NativeSessionOptions bound and equip one session.
type NativeSessionOptions struct {
	// DisableAuthentication leaves the carrier certificate interface requiring renewal.
	DisableAuthentication bool
	// MaxSteps caps the ARM instructions one bounded guest run may retire.
	// Zero selects a ceiling the local title's start-up fits inside.
	MaxSteps uint64
	// SaveStore persists what the title writes. Nil keeps writes for the
	// session only, which is what a probe wants and not what a player does.
	SaveStore wipicrt.SaveStore
	// Clock is the time source the title's frame interval is measured
	// against. Nil selects the wall clock, which runs the game at the speed it
	// was written for; a Host running ticks in a batch passes a ManualClock.
	Clock wipicrt.Clock
	// Logger receives session lifecycle events at debug level. Nil is silent.
	Logger *slog.Logger
	// AudioSink is where the title's music goes. Nil is silent, which is what
	// a Host without an audio device wants.
	AudioSink backend.AudioSink
	// Speed scales how fast the title runs against the clock above. Zero and
	// one are both the speed it was written for; see NativePlatform.SetSpeed.
	Speed float64
	// Width and Height name the handset the title is told it runs on. Zero
	// for either selects the archive's automatic handset. See
	// NativePlatform.SetScreen.
	Width, Height int
}

// nativeSessionDefaultMaxSteps covers the title's own start-up, which loads
// every file it ships before it draws anything.
const nativeSessionDefaultMaxSteps = 200_000_000

// IsNativeArchive reports whether an archive is the earlier package rather
// than the descriptor one.
//
// It reads the central directory and nothing else. A Host asks this on the way
// to every other question it has — what the game is called, and then how to
// start it — so answering it by opening the package would decompress tens of
// megabytes several times over before the title ran at all.
func IsNativeArchive(data []byte) bool {
	names, err := outerZIPNames(data)
	if err != nil {
		return false
	}
	for _, name := range names {
		if strings.EqualFold(name, adfPath) {
			return false
		}
	}
	return detect.IsKTFNativePackage(names)
}

// NativeSaveOwner names the directory a title's saves belong in. The earlier
// package carries no PID, so the module information file's application number
// is what identifies the title — it is the same number the module's own class
// factory is asked for, so a package whose number does not match its module
// would not start at all.
func NativeSaveOwner(info NativeInfo) string {
	if info.ApplicationID == 0 {
		return ""
	}
	return strconv.FormatUint(uint64(info.ApplicationID), 10)
}

// StartNativeSession loads a package and runs the title up to the point where
// it is waiting for its first frame.
func StartNativeSession(ctx context.Context, data []byte, options NativeSessionOptions) (*NativeSession, error) {
	archive, err := OpenNative(data)
	if err != nil {
		return nil, err
	}
	steps := options.MaxSteps
	if steps == 0 {
		steps = nativeSessionDefaultMaxSteps
	}
	client, err := LoadNativeClient(archive, armcore.CoreOptions{MaxSteps: steps, Quantum: ktfQuantum})
	if err != nil {
		return nil, err
	}
	platform := NewNativePlatform(client, archive, options.Clock)
	if options.DisableAuthentication {
		platform.authentication = backend.AuthenticationOff
	}
	platform.SetSpeed(options.Speed)
	// Before Boot, because Install builds the screen from it.
	platform.SetScreen(options.Width, options.Height)
	platform.AttachSaves(options.SaveStore)
	platform.AttachAudio(options.AudioSink)
	platform.audio.SetLogger(options.Logger)
	if err := platform.Boot(ctx); err != nil {
		return nil, err
	}
	session := &NativeSession{
		archiveIdentity: backend.SaveIdentity(data), options: options,
		Archive:  archive,
		Client:   client,
		platform: platform,
		clock:    platform.clock,
		source:   platform.source,
		started:  platform.clock.Now(),
		logger:   options.Logger,
	}
	if options.Logger != nil {
		options.Logger.Debug("KTF native session started",
			"name", archive.Info.Name, "application", archive.Info.ApplicationID,
			"frame", platform.FrameInterval())
	}
	return session, nil
}

// Platform exposes the served surface, for the probes that drive it directly.
func (session *NativeSession) Platform() *NativePlatform {
	if session == nil {
		return nil
	}
	return session.platform
}

// Authentication reports the verifier selected for the module, independently
// of the status the guest receives for any particular record.
func (session *NativeSession) Authentication() backend.AuthenticationStatus {
	if session == nil || session.platform == nil {
		return backend.AuthenticationUnsupported
	}
	return session.platform.authentication
}

// TickFor runs the title's frame as often as it is due, for at most budget of
// guest time, and reports how long a Host should wait before the next tick.
//
// The title asked to be called back on an interval, so the wait is what is
// left of that interval rather than a number this platform chose. A Host that
// honours it runs the game at the speed it was written for.
func (session *NativeSession) TickFor(ctx context.Context, budget time.Duration) (bool, time.Duration, error) {
	return session.TickForInput(ctx, budget, nil)
}

// TickForInput returns between complete rounds when input is waiting.
// A short batch initiated by input does not signal paint saturation.
func (session *NativeSession) TickForInput(ctx context.Context, budget time.Duration, pending func() bool) (bool, time.Duration, error) {
	if session == nil {
		return false, 0, fmt.Errorf("KTF native session is not started")
	}
	session.run.Lock()
	defer session.run.Unlock()
	if session == nil || session.platform == nil {
		return false, 0, fmt.Errorf("KTF native session is not started")
	}
	deadline := session.clock.Now().Add(budget)
	progressed := false
	for {
		ran, err := session.platform.Tick(ctx)
		if err != nil {
			return progressed, 0, err
		}
		if !ran {
			break
		}
		progressed = true
		if err := session.serviceCheat(); err != nil {
			return progressed, 0, err
		}
		if pending != nil && pending() {
			return progressed, 0, nil
		}
		if budget <= 0 || !session.clock.Now().Before(deadline) {
			break
		}
	}
	return progressed, session.platform.UntilNextFrame(), nil
}

// Tick runs at most one frame.
func (session *NativeSession) Tick(ctx context.Context) (bool, error) {
	progressed, _, err := session.TickFor(ctx, 0)
	return progressed, err
}

// Frame answers the last picture the title drew, with its size and the number
// of frames it has ended. The bytes belong to the caller.
func (session *NativeSession) Frame() ([]byte, int, int, uint32) {
	if session == nil || session.platform == nil {
		return nil, 0, 0, 0
	}
	frame, presents := session.platform.Frame()
	if frame == nil {
		return nil, 0, 0, 0
	}
	bounds := session.platform.screen.visibleBounds()
	if bounds == frame.Bounds() {
		return append([]byte(nil), frame.Pix...), bounds.Dx(), bounds.Dy(), uint32(presents)
	}
	out := image.NewRGBA(bounds.Sub(bounds.Min))
	draw.Draw(out, out.Bounds(), frame, bounds.Min, draw.Src)
	return out.Pix, bounds.Dx(), bounds.Dy(), uint32(presents)
}

// FrameDigest fingerprints the current screen. A route waits on what the
// screen is doing — steady, or changed — and asking that every tick through
// Frame would copy the whole picture out only to throw it away, so the hash is
// taken over the frame in place. It is the same contract the descriptor
// package's Client.FrameDigest answers, which is what lets one route runner
// drive both generations.
//
// It is a fingerprint and not an identity: two different screens can collide.
// For deciding whether a title is still animating that is harmless.
func (session *NativeSession) FrameDigest() uint64 {
	if session == nil {
		return 0
	}
	return session.platform.FrameDigest()
}

// Flushes reports how many frames the title has ended, without copying one.
func (session *NativeSession) Flushes() uint32 {
	if session == nil || session.platform == nil {
		return 0
	}
	_, presents := session.platform.Frame()
	return uint32(presents)
}

// SendKey delivers one key event, in the WIPI codes every Host here already
// speaks. See nativeKeyCode for what they become.
func (session *NativeSession) SendKey(ctx context.Context, eventType, key int32) error {
	if session == nil {
		return fmt.Errorf("KTF native session is not started")
	}
	session.run.Lock()
	defer session.run.Unlock()
	if session == nil || session.platform == nil {
		return fmt.Errorf("KTF native session is not started")
	}
	code, ok := nativeKeyCode(key)
	if !ok {
		// A key this handset has no code for is dropped rather than sent as
		// itself: an unmapped value is not a key the title can act on, and
		// sending it would be indistinguishable from a mapping that is wrong.
		return nil
	}
	pressed, deliver, ok := nativeKeyEvent(eventType)
	if !ok {
		return fmt.Errorf("KTF native key event type %d is not one of pressed, released or repeated", eventType)
	}
	if !deliver {
		return nil
	}
	return session.platform.Key(ctx, code, pressed)
}

// nativeKeyEvent says what one WIPI key event type becomes here, and deliver is
// what a repeat needs: nothing is sent for one.
//
// A title in this package takes a key as an application event, and it compares
// against two of them: pressed and released. There is no repeated event to
// send, and forwarding one as a press would deliver a second press with no
// release between — which no handset does, and which a title that reads a
// press as a fresh tap acts on twice. A held key stays held without it,
// because the title tracks the press and the release itself.
func nativeKeyEvent(eventType int32) (pressed, deliver, ok bool) {
	switch eventType {
	case wipicrt.KeyPressed:
		return true, true, true
	case wipicrt.KeyReleased:
		return false, true, true
	case wipicrt.KeyRepeated:
		return false, false, true
	}
	return false, false, false
}

// SetSpeed scales how fast the title runs. It is the same setting and the same
// range the descriptor package's games take, because it is the same question a
// Host is asking; what differs is only which clock underneath it moves.
func (session *NativeSession) SetSpeed(multiplier float64) {
	if session == nil {
		return
	}
	session.run.Lock()
	defer session.run.Unlock()
	if session == nil || session.platform == nil {
		return
	}
	session.platform.SetSpeed(multiplier)
}

// Speed reports the multiplier in force.
func (session *NativeSession) Speed() float64 {
	if session == nil || session.platform == nil {
		return 1
	}
	return session.platform.Speed()
}

// GuestElapsed reports how much time the title has seen pass.
func (session *NativeSession) GuestElapsed() time.Duration {
	if session == nil {
		return 0
	}
	return session.clock.Now().Sub(session.started)
}

// NextDeadline reports when the next guest work is due, converted to the
// host clock. Real-time hosts can wait until then and manual clocks can skip
// to it even when the guest runs at a different speed.
func (session *NativeSession) NextDeadline() (time.Time, bool) {
	if session == nil || session.platform == nil {
		return time.Time{}, false
	}
	due, ok := session.platform.NextFrame()
	if !ok {
		return time.Time{}, false
	}
	return session.platform.pace.SourceInstant(due), true
}

// SkipToNextDeadline moves a manual clock to the next guest deadline. A
// posted event is due now. A wall clock or an empty schedule returns false.
func (session *NativeSession) SkipToNextDeadline() bool {
	if session == nil {
		return false
	}
	session.run.Lock()
	defer session.run.Unlock()
	manual, ok := session.source.(*wipicrt.ManualClock)
	if !ok {
		return false
	}
	deadline, ok := session.NextDeadline()
	if !ok {
		return false
	}
	manual.Set(deadline)
	return true
}

// Name is what the module information file calls the title.
func (session *NativeSession) Name() string {
	if session == nil || session.Archive == nil {
		return ""
	}
	return session.Archive.Info.Name
}

// SaveOwner names the directory this title's saves belong in.
func (session *NativeSession) SaveOwner() string {
	if session == nil || session.Archive == nil {
		return ""
	}
	return NativeSaveOwner(session.Archive.Info)
}

// Close releases the session. There are no guest threads here — the title runs
// only inside the frame it asked for — so this only writes out what the title
// has not had a boundary to save at yet, asks the store once more for what an
// earlier boundary was refused, and drops the platform.
func (session *NativeSession) Close() {
	if session == nil {
		return
	}
	session.run.Lock()
	defer session.run.Unlock()
	if session.platform != nil {
		session.platform.closeSaves()
	}
	session.platform = nil
}
