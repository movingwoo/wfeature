// Package session drives one emulation session without knowing what its Host
// intends to do with the frames. Every Host needs the same four moves —
// inspect an archive, start whatever it turns out to be, tick it, send it keys
// — and the differences between the platforms behind those moves belong here
// rather than in each entry point.
//
// The platforms are not the same shape underneath. KTF and LGT hand the Host a
// finished frame and count their own flushes; the MIDP runtimes draw into a
// framebuffer the Host supplies and have no tick of their own. A Host that
// wants a picture should not have to know which it is talking to, so this
// package presents one model: tick, ask whether the flush counter moved, take
// the frame if it did.
package session

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/cheat"
	"github.com/movingwoo/wfeature/internal/filter/hqx"
	"github.com/movingwoo/wfeature/internal/jvm"
	"github.com/movingwoo/wfeature/internal/keypad"
	"github.com/movingwoo/wfeature/internal/platform/detect"
	"github.com/movingwoo/wfeature/internal/platform/ktf"
	"github.com/movingwoo/wfeature/internal/platform/lgt"
	"github.com/movingwoo/wfeature/internal/platform/skt"
	"github.com/movingwoo/wfeature/internal/platform/skt/clet"
)

// DefaultWidth and DefaultHeight are the handset screen every platform here
// was written against.
const (
	DefaultWidth  = 240
	DefaultHeight = 320
)

// FramePace is what a tick asks for on the MIDP runtimes, which only run what
// a Host callback deferred and so never report themselves idle. In a browser
// that went unnoticed — the page ticked them from its frame clock — but a Host
// that believes "no wait" and ticks again immediately spins a core. One frame
// at sixty hertz is the clock they were written against.
//
// It is a poll interval and not a pace: those runtimes read the wall clock
// directly, so ticking them early or late changes only how promptly deferred
// work runs. LGT is the platform where that distinction matters, and it does
// not use this — a fixed wait there sets the game's speed rather than its
// responsiveness, which is why it paces itself instead.
const FramePace = 16 * time.Millisecond

// Summary names a game well enough to load its saves and label a run. Every
// platform answers with the same keys, so a Host can act on it without a
// switch of its own.
type Summary struct {
	ezJava    bool
	Platform  string `json:"platform"`
	AID       string `json:"aid,omitempty"`
	PID       string `json:"pid,omitempty"`
	Name      string `json:"name,omitempty"`
	SaveOwner string `json:"save_owner,omitempty"`
	MainClass string `json:"main_class,omitempty"`
	// EarlierSaveOwner is the directory an earlier release kept the saves in,
	// when it is not SaveOwner; see MigrateSaveOwner. It is the Host's to act
	// on and is not sent to a page.
	EarlierSaveOwner string `json:"-"`
	// ScreenWidth and ScreenHeight are the handset a start that names no
	// screen runs this archive on: the one the archive says it was packaged
	// for where it says so — a KTF descriptor's DisplaySize, an SKT archive's
	// resource names — and the 240x320 default otherwise. A Host shows it
	// beside a setting whose automatic choice sends no size, because only
	// this side can read the archive.
	ScreenWidth  int `json:"-"`
	ScreenHeight int `json:"-"`
	// Clet is set for an SKT native package: a WIPI-C program that runs on
	// SKT's own Clet engine (see skt_native.go). The engine paces itself on
	// the guest's deadlines as the KTF runtime does and accepts any manual
	// clock, so a Host that drives the KTF clock itself — a batch run's
	// ktf.ManualClock — drives this one with the same clock.
	Clet bool `json:"-"`
}

// PreparedArchive ties the Host's save-owner decision to the bytes it will
// launch. It borrows those bytes; the caller must keep them unchanged.
type PreparedArchive struct {
	data    []byte
	summary Summary
}

// PrepareArchive inspects a game for admission before starting or restoring it.
func PrepareArchive(data []byte) (PreparedArchive, error) {
	summary, err := Inspect(data)
	if err != nil {
		return PreparedArchive{}, err
	}
	return PreparedArchive{data: data, summary: summary}, nil
}

func (a PreparedArchive) Summary() Summary { return a.summary }

// Inspect reads an archive far enough to name the game and the directory its
// saves belong in. A broken archive still reports its platform: "this is a KTF
// archive and it is damaged" is a different problem from "I cannot tell what
// this is", and a Host should be able to say which.
func Inspect(archive []byte) (Summary, error) {
	platform, reason, err := detect.Classify(archive)
	if err != nil {
		// A locked package is refused by what it is rather than by the read
		// error it produced, for the same reason a zip of zips is: the remedy
		// is not the one a read error sends a person looking for. The loader's
		// sentence is kept behind it because it names the entry that is
		// locked, which is worth having in a log.
		if reason == detect.ReasonDRMWrapped {
			return Summary{}, fmt.Errorf("%w: %s", ErrDRMWrapped, err)
		}
		return Summary{}, err
	}
	return inspectPlatform(archive, platform)
}

func inspectPlatform(archive []byte, platform detect.Platform) (Summary, error) {
	summary := Summary{Platform: string(platform), ScreenWidth: DefaultWidth, ScreenHeight: DefaultHeight}
	switch platform {
	case detect.KTF:
		// The vendor ships two generations of package, and only one of them
		// has a descriptor. The earlier one names itself in its module
		// information file instead. See docs/history/ktf.md, "An earlier KTF package".
		if ktf.IsNativeArchive(archive) {
			opened, err := ktf.OpenNative(archive)
			if err != nil {
				return summary, err
			}
			summary.AID = strconv.FormatUint(uint64(opened.Info.ApplicationID), 10)
			summary.Name = opened.Info.Name
			summary.SaveOwner = ktf.NativeSaveOwner(opened.Info)
			summary.ScreenWidth, summary.ScreenHeight = opened.AutomaticScreen()
			return summary, nil
		}
		opened, err := ktf.Open(archive)
		if err != nil {
			return summary, err
		}
		summary.AID = opened.Descriptor.AID
		summary.PID = opened.Descriptor.PID
		// The owner is the PID rather than the AID: distinct games ship the
		// same AID, and a save wins over packaged data, so an AID-keyed
		// directory would let one game shadow another's shipped files.
		summary.SaveOwner = ktf.SaveOwner(opened.Descriptor)
		summary.EarlierSaveOwner = ktf.EarlierSaveOwner(opened.Descriptor)
		summary.MainClass = opened.Descriptor.MainClass
		summary.ScreenWidth, summary.ScreenHeight = ktf.AutomaticScreen(opened.Descriptor)
	case detect.LGT:
		summary.ezJava = detect.IsEZJavaArchive(archive)
		if !summary.ezJava {
			opened, err := lgt.Open(archive)
			if err != nil {
				return summary, err
			}
			summary.AID = opened.Descriptor.AID
			summary.PID = opened.Descriptor.PID
			summary.SaveOwner = lgt.SaveOwner(opened.Descriptor)
			summary.EarlierSaveOwner = lgt.EarlierSaveOwner(opened.Descriptor)
			summary.MainClass = opened.Descriptor.MClass
			break
		}
		fallthrough // LGT ezJava uses the shared MIDP engine.
	case detect.SKT:
		// A native package is a WIPI-C executable rather than a JAR, and it
		// names itself by its program number alone; see skt_native.go.
		if skt.IsNativeArchive(archive) {
			opened, err := skt.OpenNative(archive)
			if err != nil {
				return summary, err
			}
			summary.SaveOwner = skt.NativeSaveOwner(opened)
			summary.Clet = true
			return summary, nil
		}
		opened, err := skt.Open(archive)
		if err != nil {
			return summary, err
		}
		summary.ScreenWidth, summary.ScreenHeight = sktScreen(opened, Options{})
		if opened.Script != nil {
			summary.Name = opened.Script.Name
			summary.SaveOwner = opened.ScriptSaveOwner
			return summary, nil
		}
		summary.Name = opened.Descriptor.Name
		summary.SaveOwner = skt.SaveOwner(opened.Descriptor)
		summary.EarlierSaveOwner = skt.EarlierSaveOwner(opened.Descriptor)
		summary.MainClass = opened.Descriptor.MainClass
	default:
		// A zip of zips is refused by its own shape rather than by the
		// descriptor it has no room for: each entry is a whole game and the
		// choice of which one belongs to the person holding it.
		if detect.ArchiveOfArchives(archive) {
			return summary, ErrArchiveOfArchives
		}
		return summary, ErrUnsupportedArchive
	}
	return summary, nil
}

// Options configures a session. The zero value runs a silent session at the
// original speed on a handset-sized screen.
type Options struct {
	// DisableAuthentication opts out of automatic compatibility for diagnostics.
	DisableAuthentication bool
	SaveStore             backend.SaveStore
	AudioSink             backend.AudioSink
	// FrameUpdates optionally receives owned intermediate frames during long
	// callbacks. The Host must drain it independently of session execution.
	FrameUpdates chan<- backend.FrameUpdate
	FrameEpoch   uint64
	Logger       *slog.Logger

	// Speed scales the pace of the platforms that own a clock. Zero and 1 both
	// mean the speed the game was written for.
	Speed float64
	// Scale magnifies a finished frame with the hqx filter. It applies only to
	// the platforms that hand the Host a frame; the MIDP runtimes draw into
	// the surface they were given and enforce its size, so a magnified surface
	// there would reject every frame they produce.
	Scale int
	// Width and Height size the screen. Zero lets the platform choose: the
	// handset the archive says it was packaged for where it says so (a KTF
	// descriptor's DisplaySize, an SKT archive's resource names), and the
	// 240x320 default otherwise; Summary says which. A Host names both sides
	// or neither: on KTF a pair that is not two positive sides names nothing
	// and the descriptor decides.
	Width, Height int
	// TraceLimit is how many recent boundary events the diagnostics keep in
	// order. Hosts pass a limit in debug builds and zero in release.
	TraceLimit int
	// Clock optionally supplies KTF guest and Host input time for deterministic
	// CLI probes. Other platforms retain their own clock contracts.
	Clock interface{ Now() time.Time }
}

func (o Options) width() int {
	if o.Width > 0 {
		return o.Width
	}
	return DefaultWidth
}

func (o Options) height() int {
	if o.Height > 0 {
		return o.Height
	}
	return DefaultHeight
}

func (o Options) scale() int {
	if o.Scale > 1 {
		return o.Scale
	}
	return 1
}

// Session is one running game. It is driven from a single goroutine — Tick,
// SendKey and Frame are not safe to call concurrently — which is what every
// Host does anyway, because guest code is not re-entrant.
type Session struct {
	platform        detect.Platform
	summary         Summary
	options         Options
	archiveIdentity [32]byte

	// engine is the platform session running the game, or nil once there is
	// none. See engine.go.
	engine engine

	// Only the session owner and its suspended foreground operation
	// share these fields. They are never part of a checkpoint.
	inFlight     bool
	keySlots     int
	closePending bool

	// startedAt anchors the guest audio timeline for the MIDP runtimes, which
	// are advanced by the Host rather than by a clock of their own.
	startedAt time.Time

	// repeat is the handset's key repeat, which this layer makes rather than
	// forwards. See repeatDue.
	repeat keypad.Repeat
	// held tracks what the WIPI Java path told the guest is down, so a repeat
	// can name it. That path delivers what the Host reports — the pad rule is
	// the other two platforms', for the reason `docs/ktf.md` measured — so the
	// zero value, which passes every key through, is the whole of it here. The
	// MIDP runtime has a pad of its own and answers for itself.
	held keypad.Pad
	// KTF checkpoints retain all Host holds for reconciliation after adoption,
	// including action keys that are not the pad's last repeating key.
	heldKeys    []int32
	pointerHeld checkpointPointerState
	// paused is whether the Host has told the guest that nobody is watching.
	// It is kept here rather than asked of the platform because the three
	// platforms answer it three different ways — one has a lifecycle state,
	// one has a pair of entry points and no state at all — and because it is
	// what makes the pair safe to call twice: a Host parks on a socket that
	// dropped, and a socket can drop while a park is already under way.
	paused bool
	// speed is the multiplier the Host last asked for, which the repeat clock
	// runs at. Zero is the speed the game was written for.
	speed float64
	// lastTick is when the repeat clock was last advanced, and now is that
	// clock — a seam a test moves by hand, because a cadence measured in
	// hundreds of milliseconds is not something to wait out.
	lastTick time.Time
	now      func() time.Time

	// scaler holds the magnification filter's working buffers between frames.
	// It is here rather than in the filter because a session is what has a
	// stream of frames, and one is what a Scaler belongs to; frames are taken
	// on one goroutine, which is the same discipline the platforms behind them
	// already require.
	scaler hqx.Scaler

	// exitReason is what the platform said when the game ended itself. It is
	// kept because the ending arrives at whichever call happened to be running
	// — a tick, a key, a touch — and is read later by a Host writing a report,
	// by which time the session is closed and the platform is gone.
	exitReason string

	// failed is the panic a guest raised on the Host's own goroutine, kept so
	// that every later call answers with it rather than re-entering a machine
	// that is halfway through something. See guard.go.
	failed error
}

// Start loads the archive, works out what it is, and runs it up to the point
// where it is waiting for its first tick.
//
// KTF's sliced start is not used here. It exists so a browser can keep
// painting during the tens of seconds a real startApp takes; a Host that can
// run this on its own goroutine has nothing to keep alive.
//
// A start runs the archive's own initialization and its entry point, which is
// the least exercised guest code there is: an archive this emulator cannot run
// at all fails here rather than later. So a panic raised in there becomes the
// start's error, the same way it does for a KTF start running on a goroutine
// of its own; see guard.go and `backend.GuestPanic`.
//
// **What a panicking start leaves behind is not recovered**, and cannot be
// from here: a platform session is handed over only once it has been built, so
// one that panicked halfway is unreachable — including whatever guest threads
// it had already started. That is a bounded loss per refused archive, against
// a process that used to end.
func Start(ctx context.Context, archive []byte, options Options) (*Session, error) {
	return (PreparedArchive{data: archive}).Start(ctx, options)
}

// Start launches the archive whose metadata the Host used for admission.
func (a PreparedArchive) Start(ctx context.Context, options Options) (started *Session, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			started, err = nil, backend.GuestPanic(options.Logger, "session start", recovered)
		}
	}()
	if a.summary.Platform == "" {
		platform, err := detect.Archive(a.data)
		if err != nil {
			return nil, err
		}
		a.summary, err = inspectPlatform(a.data, platform)
		if err != nil {
			return nil, err
		}
	}
	archive, summary := a.data, a.summary
	platform := detect.Platform(summary.Platform)
	// The repeat clock takes the speed the same way SetSpeed gives it to it: a
	// session started at a multiplier is a guest already running at that pace.
	options.Speed = backend.ClampSpeed(options.Speed)
	session := &Session{platform: platform, summary: summary, options: options, speed: options.Speed, archiveIdentity: backend.SaveIdentity(archive)}
	if options.Clock != nil {
		session.now = options.Clock.Now
	}

	switch platform {
	case detect.KTF:
		if ktf.IsNativeArchive(archive) {
			started, err := ktf.StartNativeSession(ctx, archive, ktfNativeOptions(options))
			if err != nil {
				return nil, startEndedOrFailed(err)
			}
			session.engine = ktfNativeEngine{started}
			session.startedAt = time.Now()
			return session, nil
		}
		started, err := ktf.StartSession(ctx, archive, ktfOptions(options))
		if err != nil {
			return nil, startEndedOrFailed(err)
		}
		started.TimeHostPhases(options.TraceLimit > 0)
		session.engine = ktfEngine{started}
	case detect.LGT:
		if !summary.ezJava {
			started, err := lgt.StartSession(ctx, archive, lgtOptions(options))
			if err != nil {
				return nil, startEndedOrFailed(err)
			}
			session.engine = lgtEngine{started}
			break
		}
		fallthrough
	case detect.SKT:
		if skt.IsNativeArchive(archive) {
			program, _, err := sktNativeProgram(archive, options.DisableAuthentication)
			if err != nil {
				return nil, err
			}
			started, err := clet.StartCletSession(ctx, program, cletOptions(options))
			if err != nil {
				return nil, startEndedOrFailed(err)
			}
			started.TimeHostPhases(options.TraceLimit > 0)
			session.engine = cletEngine{started}
			break
		}
		opened, err := skt.Open(archive)
		if err != nil {
			return nil, err
		}
		// The archive is opened before the screen is built, because on this
		// vendor the archive is the only thing that says which handset it was
		// packaged for.
		surface, err := newCaptureFramebuffer(sktScreen(opened, options))
		if err != nil {
			return nil, err
		}
		if opened.Script != nil {
			started, err := skt.StartScript(ctx, opened, skt.ScriptOptions{
				Framebuffer: surface, SaveStore: options.SaveStore,
				AudioSink: options.AudioSink, Logger: options.Logger, Speed: options.Speed,
				DisableAuthentication: options.DisableAuthentication,
			})
			if started != nil {
				session.engine = sktScriptEngine{started, surface}
			}
			if err != nil {
				session.Close()
				return nil, startEndedOrFailed(err)
			}
			break
		}
		runtime, err := skt.Start(opened, skt.Options{
			DisableAuthentication: options.DisableAuthentication,
			JVM:                   jvm.Options{Logger: options.Logger},
			Framebuffer:           surface,
			SaveStore:             options.SaveStore,
			Speed:                 options.Speed,
		})
		// A failed start still hands back the runtime it got to, and closing
		// it is the Host's job either way.
		if runtime != nil {
			session.engine = sktJavaEngine{runtime, surface}
		}
		if err != nil {
			session.Close()
			return nil, startEndedOrFailed(err)
		}
		if options.AudioSink != nil {
			runtime.AttachAudioSink(options.AudioSink)
		}
	default:
		// Inspect already refused this, so reaching here means the two switches
		// disagree about which platforms exist. Returning a started-looking
		// session with nothing in it would be the worse failure.
		return nil, ErrUnsupportedArchive
	}
	session.startedAt = time.Now()
	return session, nil
}

// sktScreen is the handset an SKT start runs on. A Host that asked for a size
// keeps it; one that did not is given the archive's own answer. Inspect asks
// it with no size to say what a start naming none would take, so the two
// cannot disagree. See skt.PackagedScreen.
func sktScreen(opened *skt.Archive, options Options) (width, height int) {
	width, height = options.width(), options.height()
	if opened.Script != nil {
		if options.Width == 0 {
			width = opened.Script.Width
		}
		if options.Height == 0 {
			height = opened.Script.Height
		}
	}
	if options.Width == 0 && options.Height == 0 {
		if packagedWidth, packagedHeight, packaged := skt.PackagedScreen(opened); packaged {
			width, height = packagedWidth, packagedHeight
		}
	}
	return width, height
}

// SkipToNextDeadline moves a KTF manual clock to pending work. A wall clock or
// a platform without a manual clock returns false and requires ordinary pacing.
func (s *Session) SkipToNextDeadline() bool {
	return s.engine != nil && s.engine.skipToNextDeadline()
}

// VirtualClock reports whether the guest's clock moves only when a tick moves
// it. LGT's does: a tick stands for a span of guest time whether or not the
// Host waits that long before the next one, so a Host that is not showing the
// game to anybody can run the ticks back to back and get the run a paced Host
// would have had. The wait a tick reports is then pacing, not something the
// guest is owed.
func (s *Session) VirtualClock() bool { return s != nil && s.engine != nil && s.engine.virtualClock() }

// Platform reports which platform answered for the archive.
func (s *Session) Platform() string { return string(s.platform) }

// Summary reports the game's identity.
func (s *Session) Summary() Summary { return s.summary }

// KTF exposes the KTF session for the surfaces that only exist there — the
// profiler and the diagnostics report. It is nil on every other platform,
// which is the answer a Host needs anyway.
func (s *Session) KTF() *ktf.Session {
	if e, ok := s.engine.(ktfEngine); ok {
		return e.session
	}
	return nil
}

// CletDiagnostics is the SKT native (Clet) session's boundary trace, for the
// probes; the second return is false on every other platform.
func (s *Session) CletDiagnostics() (clet.Diagnostics, bool) {
	if s == nil {
		return clet.Diagnostics{}, false
	}
	e, ok := s.engine.(cletEngine)
	if !ok {
		return clet.Diagnostics{}, false
	}
	return e.session.Diagnostics(), true
}

// LGT is the LGT session, or nil for anything else. A Host asks for it to read
// what only that platform reports; see UncaughtCallbacks.
func (s *Session) LGT() *lgt.Session {
	if e, ok := s.engine.(lgtEngine); ok {
		return e.session
	}
	return nil
}

// Cheat exposes the attached cheat engine. Every platform has one now. The two
// ARM platforms give the guest a flat address space a scan can sweep; the MIDP
// runtime has no address space at all, so it builds one over its object graph
// and answers that (`docs/history/skt.md`, "A heap with addresses in it").
//
// A Host asks this rather than reaching through KTF(), which is what kept the
// engine LGT already had from ever being reachable from the browser.
func (s *Session) Cheat() *cheat.Session {
	if s == nil || s.engine == nil {
		return nil
	}
	return s.engine.cheat()
}

// CheatConsole is the text command console bound to Cheat(), and is nil
// wherever that is.
func (s *Session) CheatConsole() *cheat.Console {
	if s == nil || s.engine == nil {
		return nil
	}
	return s.engine.cheatConsole()
}

// UncaughtCallbacks reports how many guest callbacks ended in an exception
// nothing caught, and what the first one said. The session survived each of
// them, so a report that carried only how the game ended would read a title
// failing every paint as a title that played. A platform that runs no Java
// answers none.
func (s *Session) UncaughtCallbacks() (uint64, string) {
	if s == nil || s.engine == nil {
		return 0, ""
	}
	return s.engine.uncaughtCallbacks()
}

// Progress is what one tick did.
type Progress struct {
	// Progressed reports whether guest code ran.
	Progressed bool
	// Wait is how long the guest itself asked to be left alone. A Host that
	// honours it runs the game at the pace it was written for; one that rounds
	// it up to a frame boundary loses the difference out of every wait, and a
	// game takes one between every pair of frames.
	Wait time.Duration
	// Flushes counts frames the game has finished. A Host takes a new frame
	// only when this moves.
	Flushes uint64
	// Exited reports that the game ended. The session is closed by then.
	Exited bool
	// ExitReason is where the ending came from, when Exited is set: the
	// platform call that ended the game and, where the platform could name
	// one, the guest address that made it. It is empty on every other tick.
	//
	// **An ending with nothing attached is indistinguishable from a crash to
	// whoever reads it.** A title of this era ends itself for ordinary
	// reasons — a quit menu, a first-run notice asking to be restarted — and a
	// Host that reports only "the game exited" turns all of them into the same
	// unreadable line, which is how a sweep files a working title as broken.
	ExitReason string
}

// ErrNotRunning is returned once the session has ended.
var ErrNotRunning = errors.New("session: no game is running")

// ErrPaused is returned by a tick on a game that has been parked. It is not a
// failure: it says the Host asked a game to run that it had already told to
// stop, which is a Host that has lost track of its own session rather than a
// game that has gone wrong.
var ErrPaused = errors.New("session: the game is paused")

// ErrUnsupportedArchive is returned for an archive no vendor claimed. The
// vendors are KTF, LGT and SKT; a bare MIDlet with no carrier behind it is not
// one of them, and saying so is more use to a Host than trying to run it and
// failing somewhere further in.
var ErrUnsupportedArchive = errors.New("session: the archive is not a KTF, LGT or SKT game")

// ErrArchiveOfArchives is returned for a zip whose entries are all zips. It is
// a separate answer from "no vendor claimed this" because it has a different
// remedy: there is nothing wrong with the file, it is a bag of games rather
// than a game, and unpacking it gives the person one archive per game.
var ErrArchiveOfArchives = errors.New("session: this zip contains only other zips; unpack it and add each game separately")

// ErrDRMWrapped is returned for a package whose payload was locked before it
// was distributed. It is a separate answer from "this archive is damaged" and
// from "no vendor claimed it" because both of those send a person to look for
// a remedy that does not exist here: the file is intact and it is the format
// it claims to be, and the key that decrypts what is inside it belongs to the
// network that issued the file rather than to anyone holding it.
var ErrDRMWrapped = errors.New("session: this package is locked; the key that opens it is not this emulator's to have")

// Tick advances the game by at most budget of guest execution. The budget
// bounds how many service rounds are started rather than how long one takes:
// a foreground call can yield to its owner during a round, but Tick still
// returns only after completing that round.
//
// It runs guest code, so a panic raised in there becomes this tick's error;
// see guard.go.
func (s *Session) Tick(ctx context.Context, budget time.Duration) (Progress, error) {
	var progress Progress
	err := s.guarded("session tick", func() error {
		return s.foreground(ctx, func(ctx context.Context) error {
			var err error
			progress, err = s.tick(ctx, budget)
			return err
		})
	})
	return progress, err
}

func (s *Session) tick(ctx context.Context, budget time.Duration) (Progress, error) {
	// A parked game does not run. It was told nobody is watching and a title
	// that answered by stopping its own animation is entitled to be left
	// alone until it is told otherwise — and ticking one would be the Host
	// contradicting what it just said. It is also what makes the pair worth
	// having: without this, forgetting to resume is invisible.
	if s.paused {
		return Progress{}, ErrPaused
	}
	if progress, ended, err := s.repeatDue(ctx); ended || err != nil {
		return progress, err
	}
	if s.engine == nil {
		return Progress{Exited: true}, ErrNotRunning
	}
	result, err := s.engine.tick(ctx, budget)
	progress := Progress{Progressed: result.progressed, Wait: result.wait, Flushes: s.engine.flushes()}
	if guestExited(err) {
		progress.Exited = true
		progress.ExitReason = s.noteExit(err)
		return progress, nil
	}
	if result.exited {
		progress.Exited = true
		progress.ExitReason = result.reason
		s.exitReason = result.reason
	}
	return progress, err
}

// Key actions, named the way a Host names them rather than the way any one
// platform numbers them.
const (
	KeyPress   = "press"
	KeyRelease = "release"
	KeyRepeat  = "repeat"
)

// Pointer actions. A touch is a press, any number of drags and a release, and
// the names are the Host's rather than any platform's numbering — the WIPI
// values are 1, 2 and 5, and 5 rather than 3 for a reason the specification
// has and no caller here needs to know.
const (
	PointerPress   = "press"
	PointerDrag    = "drag"
	PointerRelease = "release"
)

// ErrNoPointer is returned by a platform with no touch surface. It is not a
// failure: a Host that sends a touch to a game that cannot take one has done
// nothing wrong, and the answer says which it is so a Host can stop sending
// rather than treat the session as broken.
var ErrNoPointer = errors.New("session: this platform takes no pointer input")

// ErrExited reports that the game ended while a Host call was running it. It
// is not a failure: a guest exits when the player picks the option that quits,
// and the key that picked it is the call that carries the news.
var ErrExited = errors.New("session: the game exited")

// SendKey delivers one key event. The code is the MIDP-style value the browser
// Host has always sent; the WIPI platforms translate it.
//
// A key runs guest code, so a game can end inside one — a menu whose confirm
// key is "quit" does exactly that. That ending is reported as ErrExited rather
// than as a failure, because a Host that shows it as a failure leaves the
// player looking at an error over the last frame of a game that simply
// finished. Tick has always reported this; the input paths had not.
func (s *Session) SendKey(ctx context.Context, action string, code int32) error {
	return s.guarded("session key", func() error {
		if _, queued := s.engine.(lgtEngine); queued && !s.inFlight {
			// Enqueueing alone needs no suspended guest stack.
			return s.sendKey(ctx, action, code)
		}
		if s.keySlots > 0 {
			// Only LGT offers this window. Its SendKey appends to the
			// platform queue without entering a guest callback.
			s.keySlots--
			return s.sendKey(ctx, action, code)
		}
		return s.foreground(ctx, func(ctx context.Context) error { return s.sendKey(ctx, action, code) })
	})
}

func (s *Session) sendKey(ctx context.Context, action string, code int32) error {
	if action == KeyRepeat {
		// A Host's repeat is the operating system repeating a held keyboard
		// key, thirty a second at a cadence the user configured, and no
		// handset ever sent that. It is dropped on every platform: the two
		// that have a repeat event of their own are given the handset's
		// instead, on this session's clock rather than the browser's, and the
		// page has stopped sending these at all. See repeatDue.
		if !s.Running() {
			return ErrNotRunning
		}
		return nil
	}
	if s.engine == nil {
		return ErrNotRunning
	}
	return s.engine.sendKey(s, ctx, action, code)
}

// SendPointer delivers one touch to the game, in the guest's own screen
// coordinates: the Host has already undone whatever magnification and letter-
// boxing it put between the player's finger and the game's screen, because
// only the Host knows what it did.
//
// **A touch is not a key.** The platform that takes one dispatches it down the
// card stack the way it dispatches a key, so a title can end inside one — the
// same ErrExited a key carries.
//
// WIPI Java and native Clet touch handlers receive pointer events. The
// Host can use HasPointer to select a surface or handle ErrNoPointer on a
// session that has none.
func (s *Session) SendPointer(ctx context.Context, action string, x, y int32) error {
	return s.guarded("session pointer", func() error {
		return s.foreground(ctx, func(ctx context.Context) error { return s.sendPointer(ctx, action, x, y) })
	})
}

func (s *Session) sendPointer(ctx context.Context, action string, x, y int32) error {
	eventType, ok := ktfPointerEventType(action)
	if !ok {
		return fmt.Errorf("session: unknown pointer action %q", action)
	}
	if s.engine == nil {
		return ErrNotRunning
	}
	if err := s.endedOrFailed(s.engine.sendPointer(ctx, eventType, x, y)); err != nil {
		return err
	}
	s.pointerHeld = checkpointPointerState{Down: true, X: x, Y: y}
	if action == PointerRelease {
		s.pointerHeld = checkpointPointerState{}
	}
	return nil
}

// HasPointer reports whether a touch would reach the game. A Host asks before
// it starts sending: a page that draws its own touch layer over the canvas has
// no reason to draw one for a game that cannot be touched, and the answer is a
// property of the running session rather than of the page.
//
// KTF WIPI classes declare their pointer callback. The SKT native registry
// identifies Clet event entries with a verified coordinate argument.
func (s *Session) HasPointer() bool { return s.engine != nil && s.engine.hasPointer() }

// ktfPointerEventType maps the Host's touch vocabulary onto the WIPI values.
func ktfPointerEventType(action string) (int32, bool) {
	switch action {
	case PointerPress:
		return ktf.PointerPressed, true
	case PointerDrag:
		return ktf.PointerDragged, true
	case PointerRelease:
		return ktf.PointerReleased, true
	}
	return 0, false
}

// repeatDue makes the handset's key repeat and delivers the one it owes, which
// is what a tick does before it runs the guest.
//
// **This layer makes the repeat rather than passing one on.** The two runtimes
// with a repeat event of their own — WIPI Java's `keyNotify` and a MIDP
// Canvas's `keyRepeated` — used to be handed the browser's, which is the
// operating system repeating a held keyboard key at whatever cadence the user
// configured. A handset's is `KEYREPEAT`, "600:250": the first after 600ms,
// then one every 250ms (`docs/history/lgt.md`, "A Host repeat is not a second press",
// which measured what the two cadences do to a title). Making it here also
// gives the on-screen keypad one, which the page never sent: a thumb holding a
// button on a touchscreen is a key held down like any other.
//
// It returns a Progress and true only where the repeat ended the game, which a
// key can do on any platform that has a menu with "quit" in it.
func (s *Session) repeatDue(ctx context.Context) (Progress, bool, error) {
	elapsed := s.guestSinceLastTick()
	s.repeat.Holding(s.heldKey())
	code, due := s.repeat.Due(elapsed)
	if !due {
		return Progress{}, false, nil
	}
	// Taken before the delivery: a guest that exits inside it leaves nothing
	// to ask afterwards, and the frame it exited on is the one to draw.
	flushes := s.Flushes()
	switch err := s.deliverRepeat(ctx, code); {
	case err == nil:
		return Progress{}, false, nil
	case errors.Is(err, ErrExited):
		// endedOrFailed recorded the reason on its way to ErrExited, and an
		// ending is reported with it wherever it came from.
		return Progress{Flushes: flushes, Exited: true, ExitReason: s.exitReason}, true, nil
	default:
		return Progress{Flushes: flushes}, true, err
	}
}

// heldKey answers what the guest believes is down, which is the pad's answer
// rather than the Host's: a thumb that rolled off one direction onto another
// is holding a key the Host never pressed a second time. The platforms with no
// repeat event answer false — LGT's Clet events are a press and a release, and
// so are the earlier KTF package's.
func (s *Session) heldKey() (int32, bool) {
	if s.engine == nil {
		return 0, false
	}
	return s.engine.heldKey(s)
}

// deliverRepeat hands one repeat to a platform that has the event.
func (s *Session) deliverRepeat(ctx context.Context, code int32) error {
	if s.engine == nil {
		return nil
	}
	return s.endedOrFailed(s.engine.repeat(ctx, code))
}

// guestSinceLastTick is how much of the guest's time has passed since the last
// tick asked. It is the wall's, scaled by the speed the Host set, because that
// is what a multiplier means everywhere else here: the guest's clock runs at
// that rate and the waits between its callbacks cost that much less. A handset
// running twice as fast repeated a held key twice as often.
func (s *Session) guestSinceLastTick() time.Duration {
	now := time.Now
	if s.now != nil {
		now = s.now
	}
	at := now()
	if s.lastTick.IsZero() {
		s.lastTick = at
		return 0
	}
	elapsed := at.Sub(s.lastTick)
	s.lastTick = at
	if elapsed <= 0 {
		return 0
	}
	if s.speed > 0 {
		return time.Duration(float64(elapsed) * s.speed)
	}
	return elapsed
}

// startEndedOrFailed is endedOrFailed for a start rather than for a call on a
// running game: **a guest that ends itself before its start returns has ended,
// not failed.**
//
// A title whose first run installs itself does this on its second run — it
// reads the flag it wrote, decides there is nothing left to do and asks the
// platform to exit, inside `startApp`. The identical call one tick later is an
// ending every layer above knows how to report; arriving here it was a start
// failure, and a player saw the raw text of one where the game had simply
// finished.
//
// There is no session to hang the reason on, because there is no game — so the
// reason travels in the error, and ErrExited is what a Host matches on. See
// `docs/session.md`.
func startEndedOrFailed(err error) error {
	if err == nil {
		return nil
	}
	if guestExited(err) {
		return fmt.Errorf("%w: %w", ErrExited, err)
	}
	return err
}

// endedOrFailed sorts a guest's ending from a real failure. Both arrive as an
// error from whatever Host call was running guest code at the time, and a Host
// that cannot tell them apart shows the player a failure over the last frame of
// a game that simply finished.
func (s *Session) endedOrFailed(err error) error {
	if err == nil {
		return nil
	}
	if guestExited(err) {
		s.noteExit(err)
		return ErrExited
	}
	return err
}

// guestExited reports whether err is a guest's own ending on any engine that
// has one. Each engine names its ending with its own sentinel, and a sentinel
// left out of this list turns that engine's ending into a failure on every path
// but the ones that check it by name: a Clet that called MC_knlExit from a key,
// a pause, a resume or its start entry was reported as failing, because only
// its tick checked for clet.ErrGuestExited.
func guestExited(err error) bool {
	return errors.Is(err, ktf.ErrGuestExited) || errors.Is(err, lgt.ErrGuestExited) ||
		errors.Is(err, clet.ErrGuestExited)
}

// noteExit records how the game ended and tears the session down. The text is
// the platform's own, unwrapped only of the sentinel every layer above matches
// on: what is worth keeping is the chain in front of it, which names the call
// the guest was inside and the address it left from.
//
// The session is closed here rather than by the caller so that the reason and
// the teardown cannot get out of step — a Host reads the reason after the
// game is gone, which is the only time it has to report one.
func (s *Session) noteExit(err error) string {
	if err != nil {
		s.exitReason = err.Error()
	}
	s.Close()
	return s.exitReason
}

// ExitReason is how the game ended, once it has. It is empty while a game is
// running and for a session a Host stopped itself.
func (s *Session) ExitReason() string { return s.exitReason }

// Frame answers the current picture, magnified if the Host asked for it. ok is
// false when there is nothing to show yet.
//
// **The bytes belong to the caller.** Every platform behind this answers with a
// picture of its own rather than the one it is still drawing into, so a Host
// may hold a frame across ticks, hand it to another goroutine to encode, or
// keep it as the last thing shown — none of which is safe against a live
// buffer, and all of which is what a Host does with a frame. It also means a
// Host has no reason to copy one on the way out.
//
// Taking a frame converts what the guest drew — a palette lookup, a 565 unpack,
// a magnification pass — so it reads guest state and carries the same boundary
// the calls that run guest code do. A session a panic already ended has no
// picture to give: the Host's loop asks for one before it looks at the error
// its tick answered with, and the last thing it should do there is walk a
// half-written surface.
// Vibration reports what the guest has asked the handset's motor to do, and
// whether this platform answers the question at all.
//
// The second return is the whole of how "the core does not implement vibration"
// is said. A Host that reads false does nothing — which is the same as what it
// does for a guest that has not asked, and correctly so: neither is a reason to
// buzz. It is false rather than a zero request because the two are different
// facts and a later reader deserves to be able to tell them apart.
//
// It does not go through the guard the tick calls use. Reading a request the
// guest already recorded touches no guest memory and runs no guest code, so
// there is nothing here for a panic in the interpreter to catch; the vibrator's
// own mutex is what makes it safe beside a running tick.
func (s *Session) Vibration() (backend.Vibration, bool) {
	if s.engine == nil {
		return backend.Vibration{}, false
	}
	return s.engine.vibration()
}

func (s *Session) Frame() (rgba []byte, width, height int, ok bool) {
	if err := s.guarded("session frame", func() error {
		rgba, width, height, ok = s.frame()
		return nil
	}); err != nil {
		return nil, 0, 0, false
	}
	return rgba, width, height, ok
}

func (s *Session) frame() (rgba []byte, width, height int, ok bool) {
	frame, ok := s.frameUpdate()
	if !ok {
		return nil, 0, 0, false
	}
	if frame.Scale > 1 {
		return s.magnify(frame.RGBA, frame.Width, frame.Height)
	}
	return frame.RGBA, frame.Width, frame.Height, true
}

// FrameUpdate transfers an unscaled picture and its presentation scale to a
// Host that processes frames asynchronously. Frame keeps its synchronous,
// already-scaled contract for other Hosts.
func (s *Session) FrameUpdate() (frame backend.FrameUpdate, ok bool) {
	if err := s.guarded("session frame", func() error {
		frame, ok = s.frameUpdate()
		return nil
	}); err != nil {
		return backend.FrameUpdate{}, false
	}
	return frame, ok
}

func (s *Session) frameUpdate() (frame backend.FrameUpdate, ok bool) {
	frame.Scale = s.options.scale()
	frame.Epoch = s.options.FrameEpoch
	if s.engine != nil {
		var owned bool
		frame.RGBA, frame.Width, frame.Height, owned = s.engine.frame()
		if owned {
			// The MIDP runtimes own their surface's size, so what they drew is
			// what is shown.
			frame.Scale = 1
		}
	}
	return frame, len(frame.RGBA) > 0 && frame.Width > 0 && frame.Height > 0
}

// Screen is the guest's own screen, before any magnification. A Host lays out
// around it and reports it to whatever is drawing the picture, so what it has
// to answer is the size the platform actually took rather than the size the
// Host asked for. All three honour the request now, and a platform may still
// answer with a size of its own: what the guest took is the only answer a Host
// can lay out against.
//
// Before the first frame exists it answers the screen the platform built,
// because a Host that has just started a game asks then: the requested size
// where the platform has nothing else to say, and on KTF the handset the
// descriptor declares when the start named none.
func (s *Session) Screen() (width, height int) {
	if s.engine != nil {
		if width, height, ok := s.engine.screen(); ok {
			return width, height
		}
	}
	return s.options.width(), s.options.height()
}

// GuestElapsed is how much time has passed on the guest's own clock, and ok
// reports whether the platform has one to answer with.
//
// It is the only way a Host sees slow motion. A session that cannot keep up
// drops no frames and reports no error — it simply gives the game less time
// than the wall gave it, and every other number a Host has stays plausible
// while it happens. Comparing this against the wall over the same window is
// what says so: three quarters of a second of guest time in a second of real
// time is a game running at three quarters speed.
//
// The MIDP runtimes answer false. They read the wall clock directly rather
// than being advanced by a Host, so there is no second clock to compare.
func (s *Session) GuestElapsed() (time.Duration, bool) {
	if s.engine == nil {
		return 0, false
	}
	return s.engine.guestElapsed()
}

// Flushes reports how many frames the game has finished, which is what a Host
// compares against to decide whether Frame is worth calling.
func (s *Session) Flushes() uint64 {
	if s.engine == nil {
		return 0
	}
	return s.engine.flushes()
}

func (s *Session) magnify(frame []byte, width, height int) ([]byte, int, int, bool) {
	if len(frame) == 0 || width <= 0 || height <= 0 {
		return nil, 0, 0, false
	}
	scale := s.options.scale()
	if scale == 1 {
		return frame, width, height, true
	}
	// Magnifying here rather than in the Host keeps one implementation of the
	// filter and hands the display pixels it can draw without resampling. A
	// filter that refuses the frame gives back the original: a smaller picture
	// beats no picture, and the size travels with every frame anyway.
	scaled, scaledWidth, scaledHeight, err := s.scaler.ScaleRGBA(frame, width, height, scale)
	if err != nil {
		return frame, width, height, true
	}
	return scaled, scaledWidth, scaledHeight, true
}

// SetSpeed changes the pace of a running game. Every platform here answers it,
// and every one means the same thing by a multiplier — the guest's clock runs
// at that rate and the waits between its callbacks cost that much less — even
// though what is underneath differs: a virtual clock the tick moves on LGT, a
// scaled wall clock on KTF, and the VM's own sleeps on a MIDlet.
func (s *Session) SetSpeed(multiplier float64) {
	// The repeat clock is scaled by hand because it is this layer's own; every
	// platform below scales its clock for itself.
	s.speed = backend.ClampSpeed(multiplier)
	if s.engine != nil {
		s.speed = s.engine.setSpeed(s.speed)
	}
}

// guestPace is what an interval of guest time costs a Host at a given speed.
func guestPace(interval time.Duration, speed float64) time.Duration {
	if speed <= 0 {
		return interval
	}
	return time.Duration(float64(interval) / speed)
}

// SetScale changes the magnification applied to later frames.
func (s *Session) SetScale(scale int) {
	if scale < 1 {
		scale = 1
	}
	s.options.Scale = scale
	s.SetFrameUpdates(s.options.FrameUpdates)
}

// SetFrameUpdates attaches or detaches the Host's optional intermediate queue.
// Detach before the Host closes that queue, including when parking a session.
func (s *Session) SetFrameUpdates(output chan<- backend.FrameUpdate) {
	s.options.FrameUpdates = output
	if s.engine != nil {
		s.engine.setFrameSink(backend.FrameSink{Output: output, Scale: s.options.scale(), Epoch: s.options.FrameEpoch})
	}
}

// SetOutputEpoch invalidates previously queued Host pictures after replacement.
func (s *Session) SetOutputEpoch(epoch uint64) {
	s.options.FrameEpoch = epoch
	s.SetFrameUpdates(s.options.FrameUpdates)
}

// Scale reports the magnification in effect.
func (s *Session) Scale() int { return s.options.scale() }

// Running reports whether there is still a game to tick.
func (s *Session) Running() bool { return s.engine != nil }

// Paused reports whether the guest has been told that nobody is watching. A
// parked game is not ticked, so this is the Host's own record rather than
// something the guest could contradict.
func (s *Session) Paused() bool { return s.paused }

// Pause tells the guest that its player has gone away, and Resume that they
// are back. A Host parks a game whose page has left instead of closing it, and
// this is what makes that parking something the game knows about.
//
// **A handset did exactly this**, and it is why the callbacks exist at all: a
// call arriving suspended the application and the platform called its pause
// entry point, then its resume one when the call ended. The Host had the first
// half of that — a parked game stops being ticked — and none of the second, so
// a title came back to a clock that had moved several minutes with nothing
// having told it why. A title that stops its own animation on pause and
// re-reads the clock on resume could not, because it was never asked.
//
// It is not an error for a platform or a title to have nothing to run here.
// Half the local titles declare a pause entry point that is a prologue and a
// return, which is the title saying it has nothing to do — and the platforms
// answer nil for a title that declares none at all.
//
// Both are driven from the Host's single session goroutine, like every other
// call here, and both run guest code: a Host must not park a game while a tick
// is in flight.
func (s *Session) Pause(ctx context.Context) error {
	if s.inFlight {
		return ErrCallInProgress
	}
	return s.guarded("session pause", func() error { return s.pause(ctx) })
}

func (s *Session) pause(ctx context.Context) error {
	if !s.Running() {
		return ErrNotRunning
	}
	if s.paused {
		return nil
	}
	s.paused = true
	return s.endedOrFailed(s.engine.pause(ctx))
}

func (s *Session) Resume(ctx context.Context) error {
	if s.inFlight {
		return ErrCallInProgress
	}
	return s.guarded("session resume", func() error { return s.resume(ctx) })
}

func (s *Session) resume(ctx context.Context) error {
	if !s.Running() {
		return ErrNotRunning
	}
	if !s.paused {
		return nil
	}
	s.paused = false
	return s.endedOrFailed(s.engine.resume(ctx))
}

// closeWait is how long closing a session gives an LGT title's ending, a Java
// title's destroyApp and then its destroyClet: a close ends in bounded time on
// every platform (backend.EndingBound).
var closeWait = backend.EndingBound

// Close ends the session. It is safe to call more than once, and safe to call
// on a session whose game already exited.
// **Closing runs guest code too**, on every platform that has threads to
// unwind, so it carries the same panic boundary the rest of the calls here do
// — with two differences that matter. It runs even for a session a panic
// already ended, because that is exactly the session whose guest memory and
// worker goroutines still have to be let go of; and each platform is taken out
// of the session *before* it is closed, so a panic on the way out cannot leave
// a half-closed game that a second Close would enter again.
func (s *Session) Close() {
	if s.inFlight {
		// A suspended handler may own platform locks. Finish unwinding
		// it before ending the game and releasing its workers.
		s.closePending = true
		return
	}
	running := s.engine
	s.engine = nil
	if running != nil {
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					_ = backend.GuestPanic(s.options.Logger, "session close", recovered)
				}
			}()
			running.close()
		}()
	}
	// Nothing is held once there is no game to hold it, and a repeat that
	// outlived its session would name a key on a platform that is gone.
	s.paused = false
	s.repeat.Forget()
	s.held.Forget()
	s.heldKeys, s.pointerHeld = nil, checkpointPointerState{}
	// A captured surface goes with its platform, so a closed session answers
	// the same way on every platform: there is no frame, because there is no
	// game. A Host that wants the last picture on screen already has it — it
	// was sent when it was flushed.
}

// ktfKeyEventType maps the Host event names shared with the MIDP path to the
// WIPI keyNotify types.
// A Host's repeat is not one of them: SendKey drops it before it gets here,
// and the repeat this platform does deliver is made by repeatDue.
func ktfKeyEventType(action string) (int32, bool) {
	switch action {
	case KeyPress:
		return ktf.KeyPressed, true
	case KeyRelease:
		return ktf.KeyReleased, true
	}
	return 0, false
}

// lgtKeyEvent says what one Host key action becomes on the Clet platform, and
// deliver is what a repeat needs: nothing is sent for one.
//
// A held keyboard key is repeated by the operating system, the page forwards
// those keydowns as repeats, and this platform has no event kind for them —
// its Clet events are pressed and released, and it generates no
// `MV_KEY_REPEAT_EVENT` because no title has asked for the cadence
// (`docs/history/lgt.md` "Nothing repeats a held key"). Sending one on as a press is
// therefore not a translation but an invention: a second press with no release
// between is a thing no handset delivers, and titles read a press as a fresh
// tap. Two of the local ones dash on that tap, so holding a direction dashed
// again every time the operating system repeated the key.
func lgtKeyEvent(action string) (pressed, deliver, ok bool) {
	switch action {
	case KeyPress:
		return true, true, true
	case KeyRelease:
		return false, true, true
	}
	return false, false, false
}

// ktfKeyCode converts the browser Host's MIDP-style key codes to the WIPI
// values a WIPI game compares against; digits, star, and hash pass through.
func ktfKeyCode(code int32) int32 {
	switch code {
	case 141:
		return ktf.KeyUp
	case 146:
		return ktf.KeyDown
	case 142:
		return ktf.KeyLeft
	case 145:
		return ktf.KeyRight
	case 148:
		return ktf.KeyFire
	case 6:
		return ktf.KeyLeftSoft
	case 7:
		return ktf.KeyRightSoft
	case 9:
		return ktf.KeyThirdSoft
	case 8:
		return ktf.KeyClear
	case 10:
		return ktf.KeyCall
	case -1:
		return ktf.KeyHangup
	case 13:
		return ktf.KeyVolumeUp
	case 14:
		return ktf.KeyVolumeDown
	}
	return code
}

// captureFramebuffer is the surface the MIDP runtimes draw into. It keeps the
// most recent frame and counts them, which is what gives those platforms the
// same "has anything changed?" answer the WIPI ones report themselves.
type captureFramebuffer struct {
	width, height int

	mutex   sync.Mutex
	rgba    []byte
	flushes uint64
}

func newCaptureFramebuffer(width, height int) (*captureFramebuffer, error) {
	length, err := backend.RGBAByteLength(width, height)
	if err != nil {
		return nil, err
	}
	return &captureFramebuffer{width: width, height: height, rgba: make([]byte, length)}, nil
}

func (f *captureFramebuffer) Dimensions() (int, int) { return f.width, f.height }

func (f *captureFramebuffer) Present(frame backend.Frame) error {
	if frame.Width != f.width || frame.Height != f.height {
		return fmt.Errorf("frame %dx%d does not match the surface %dx%d",
			frame.Width, frame.Height, f.width, f.height)
	}
	length, err := backend.RGBAByteLength(frame.Width, frame.Height)
	if err != nil {
		return err
	}
	if len(frame.RGBA) != length {
		return fmt.Errorf("RGBA frame length is %d, want %d", len(frame.RGBA), length)
	}
	// The frame is only valid for the duration of Present, so the bytes are
	// copied rather than retained.
	f.mutex.Lock()
	copy(f.rgba, frame.RGBA)
	f.flushes++
	f.mutex.Unlock()
	return nil
}

func (f *captureFramebuffer) Flushes() uint64 {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return f.flushes
}

// Frame answers a copy of the retained picture, which is what the WIPI
// platforms' own Frame calls hand back too.
//
// It used to answer the retained bytes themselves, on the understanding that
// the caller reads them before ticking again. That understanding does not hold
// here: a MIDlet's own threads are goroutines, so one of them can paint — and
// Present can copy into these very bytes — while the Host is still reading the
// last picture. Copying under the lock is what makes the answer a picture
// rather than a view of one being redrawn.
func (f *captureFramebuffer) Frame() ([]byte, int, int) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	if f.flushes == 0 {
		return nil, 0, 0
	}
	return append([]byte(nil), f.rgba...), f.width, f.height
}

// Authentication reports the actual policy retained with this session.
func (session *Session) Authentication() backend.AuthenticationStatus {
	if session.options.DisableAuthentication {
		return backend.AuthenticationOff
	}
	if session.engine != nil {
		return session.engine.authentication()
	}
	return backend.AuthenticationUnsupported
}
