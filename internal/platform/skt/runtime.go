package skt

import (
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/movingwoo/wfeature/internal/api/midp"
	"github.com/movingwoo/wfeature/internal/api/skvm"
	"github.com/movingwoo/wfeature/internal/api/wipi"
	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/cheat"
	"github.com/movingwoo/wfeature/internal/curve"
	"github.com/movingwoo/wfeature/internal/jvm"
	"github.com/movingwoo/wfeature/internal/keypad"
	"github.com/movingwoo/wfeature/internal/wipic"
)

type LifecycleState string

const (
	StateCreated   LifecycleState = "created"
	StateActive    LifecycleState = "active"
	StatePaused    LifecycleState = "paused"
	StateDestroyed LifecycleState = "destroyed"
	StateError     LifecycleState = "error"
)

var (
	ErrInvalidLifecycleState = errors.New("invalid MIDlet lifecycle state")
	ErrMIDletDestroyRefused  = errors.New("MIDlet refused conditional destroy")
)

type Runtime struct {
	Archive          *Archive
	VM               *jvm.VM
	MIDlet           *jvm.Object
	authentication   backend.AuthenticationStatus
	subscriberNumber string

	events *backend.EventLoop
	logger *slog.Logger

	// destroyExpired is set once a closing session's destroyApp has had its
	// time (see destroyWait): no step window is renewed past it.
	destroyExpired atomic.Bool

	// uncaught counts the guest exceptions that ended a callback rather than
	// the session, and keeps what the first one said. See uncaught.go.
	uncaught uncaughtCallbacks
	// natives counts what each registered native was called, which is what a
	// diagnostic report is built from. See diagnostics.go.
	nativeMu   sync.RWMutex
	natives    map[string]*nativeCounter
	dispatchMu sync.Mutex
	// Only synchronous event dispatch under dispatchMu reads this hook.
	// Worker-initiated painting and lifecycle calls have no owner turn.
	dispatchYield func()
	resumeWorkers func() // Host suspension, guarded by dispatchMu
	stateMu       sync.RWMutex
	state         LifecycleState
	lastError     error
	asyncError    error
	// Selected only for original revisions whose startApp replaces a live
	// Canvas and leaves its previous workers running on every resume.
	resumeWithoutStart bool
	// Selected only for original revisions whose startApp starts again the
	// thread their pauseApp ended (classSetFixes.resumeThroughStart). It comes
	// from the archive, so a checkpoint does not carry it.
	resumeThroughStart bool
	canvasNameForm     bool
	startCompleted     bool

	// pad makes a keyboard's overlapping holds look like a thumb on a handset
	// pad. It is guarded because a Host may send keys from a different
	// goroutine than the one running the event loop.
	padMu sync.Mutex
	pad   keypad.Pad

	displayMu           sync.RWMutex
	displayOwner        *jvm.Object
	display             *jvm.Object
	currentDisplayable  *jvm.Object
	displayRevision     uint64
	pendingDisplayable  *jvm.Object
	displayUpdateQueued bool
	// refreshPending is set by XDisplay.refresh and cleared by the Host pass
	// that presents; refreshFrame is the picture it took. See presentRefresh.
	refreshPending bool
	// refreshPaceMu serializes producer frame boundaries without holding the
	// render lock during waits.
	refreshPaceMu sync.Mutex
	lastRefresh   time.Time
	// pendingSerial holds the Runnables Display.callSerially was handed. One
	// comes off per Host pass rather than all of them at once: see
	// callSeriallyRunnable.
	pendingSerial []*jvm.Object
	// Repaints requested by a serial callback belong to the next repaint
	// cycle, before the next serial callback can clear frame input.
	runningSerial bool

	framebuffer       backend.Framebuffer
	checkpointSurface *javaCheckpointFramebuffer
	frameWidth        int
	frameHeight       int
	legacyClip        bool
	renderMu          sync.Mutex
	frameRGBA         []byte
	refreshFrame      []byte
	pendingPaint      paintRect
	paintCanvas       *jvm.Object
	paintQueued       bool
	// paintPosted tracks the queued callback separately from dirty pixels:
	// serviceRepaints can paint those pixels before the Host drains that callback.
	paintPosted bool
	// jlet says this session's application class is a WIPI Jlet rather than a
	// MIDlet, which decides which class name the display objects carry. The
	// card stack and the event queue are the Jlet half's own state. See
	// wipi.go.
	jlet       bool
	cardStack  []*jvm.Object
	eventQueue *jvm.Object
	// wipiFileStreams remembers which file a writing stream belongs to, so a
	// title that writes its save through a stream reaches the save store.
	wipiStreamMu    sync.Mutex
	wipiFileStreams map[*jvm.Object]*xFileData
	// paintDeferred is a repaint the title asked for from inside its own
	// paint, held back so it becomes the next Host pass's frame rather than
	// another turn of the drain that is already running. See render.go.
	paintDeferred bool
	painting      bool
	fullScreen    map[*jvm.Object]bool
	// The one Graphics every Canvas paint draws the screen through, and which
	// stays usable after the paint returns. See screenGraphics.
	screenGraphicsObject  *jvm.Object
	screenGraphicsContext *graphicsContext
	// screenStateMu keeps that Graphics' state — clip, translation, colour,
	// font — to one caller at a time: a native that is handed it, for the
	// length of the call, and the reset a paint starts with. Its pixels have
	// renderMu as well. See lockingScreenGraphics.
	//
	// **It is taken before renderMu and never while renderMu is held.** A
	// native drawing on the screen holds it and then takes renderMu for the
	// pixels, so a holder of renderMu that waited for it would wait for good
	// (toolkitScreenGraphics).
	screenStateMu sync.Mutex

	fontMu sync.Mutex
	fonts  map[fontKey]*jvm.Object

	lcduiOnce  sync.Once
	lcduiState *lcduiState
	// textMu serializes editable text and focus state with Host IME snapshots.
	// Guest threads can call text setters outside a Host dispatch, so
	// dispatchMu alone cannot protect the snapshot-to-commit boundary.
	textMu sync.Mutex
	// textFieldPaints is which vendor XTextField the title painted on the
	// current Displayable, guarded by textMu. It sits on the runtime because
	// a paint reading the SKVM state would otherwise be what created it, and
	// it is no part of a checkpoint: after a restore it starts empty and the
	// title's next paint fills it. See xTextFieldPaints.
	textFieldPaints xTextFieldPaints
	// screenPaintQueued keeps at most one runtime-drawn screen repaint on the
	// event queue at a time, the same way paintQueued does for a Canvas.
	screenPaintQueued bool

	skvmOnce  sync.Once
	skvmState *skvmState

	// vibrator holds what the guest has asked the handset's motor to do. It
	// sits on the runtime rather than on skvmState because a Host reads it
	// every tick and the SKVM state is built on the title's first call into
	// that library — reading it would otherwise be what created it. See
	// internal/backend/vibration.go.
	vibrator backend.Vibrator

	// The cheat engine and the synthetic address space it searches. heapMu
	// guards the map's own structure — the fields behind it are guarded by the
	// interpreter — and is held for the whole of one engine operation, which
	// runs between Host passes rather than beside one. See cheat.go.
	heapMu       sync.Mutex
	heap         *heapMap
	cheat        *cheat.Session
	cheatConsole *cheat.Console
	// watches is what the write watcher has been asked to record. It has a
	// lock of its own because the interpreter fires it on a guest thread while
	// the Host adds and reads between passes; see watch.go.
	watches watchState

	audioMu sync.Mutex
	audio   *backend.Audio
	// audioTimelineMu serializes guest clock reads and audio transitions across
	// MIDP Players, WIPI Clips, SKVM clips, tones and the Host advancement pass.
	audioTimelineMu sync.Mutex
	// audioWaits are the channels a sounding clip's waiters are parked on.
	// A guest thread blocked in play or loop is waiting for the sound to be
	// over, and the session ending is one way for it to be over — otherwise
	// the thread outlives the program it belongs to. See audioClipPlay.
	audioWaits map[chan struct{}]struct{}
	// Media ownership and pending listener records are separate from the
	// audio sink. The Host pass drains their queue after guest calls return.
	mediaMu      sync.Mutex
	mediaPlayers map[backend.AudioHandle]*jvm.Object
	mediaEvents  []playerEvent

	saveMu        sync.RWMutex
	saveStore     backend.SaveStore
	savePendingMu sync.Mutex
	pendingSaves  map[string][]byte
	rmsOnce       sync.Once
	rmsState      *rmsState
	// fileMu guards the session's files: the one state each path has, which
	// every handle on it shares, the removal list as the store holds it, and
	// each handle's position and open state. See skvm_file.go.
	fileMu       sync.Mutex
	files        map[string]*xFileNode
	removedFiles map[string]bool
	// wipiDirectories are the directories WIPI FileSystem.mkdir made, by save
	// key, as the store's directory list holds them: read once per session,
	// nil until then. The store holds no directory of its own, only the files
	// below one, so the list is what keeps an empty one. fileMu guards it. See
	// wipi_filesystem.go.
	wipiDirectories map[string]bool
	// wipiDatabaseMu guards the WIPI DataBase state: one record list per name,
	// shared by every DataBase object open on it, and the index of the
	// databases the store holds, read once. See wipi_database.go.
	wipiDatabaseMu    sync.Mutex
	wipiDatabases     map[string]*wipiDatabase
	wipiDatabaseIndex map[string]int32
	// now reads the wall clock RecordStore.getLastModified reports. It is a
	// field so a test can pin it; nothing else in this runtime depends on
	// real time.
	now func() int64
	// pace is the clock the guest sees, and paceStart is its zero. A MIDlet
	// keeps its own frame loop on a thread that sleeps, so a speed setting
	// here has to reach both halves of what that loop does: the sleeps, which
	// the VM takes through Options.Speed, and the clock the loop measures
	// against, which is this. Scaling one without the other would leave a
	// title stepping half as far each time it was called twice as often.
	pace      *backend.SpeedClock
	paceStart time.Time
}

// SetSpeed scales how fast the MIDlet runs. It takes the same numbers every
// platform here takes; see backend.ClampSpeed.
func (runtime *Runtime) SetSpeed(multiplier float64) {
	if runtime == nil || runtime.pace == nil {
		return
	}
	runtime.dispatchMu.Lock()
	defer runtime.dispatchMu.Unlock()
	runtime.audioTimelineMu.Lock()
	defer runtime.audioTimelineMu.Unlock()
	instant := runtime.pace.SetSpeed(multiplier)
	runtime.audioMu.Lock()
	audio := runtime.audio
	runtime.audioMu.Unlock()
	if audio != nil {
		_ = audio.SetPlaybackRate(instant.Sub(runtime.paceStart), multiplier)
	}
}

// Speed reports the multiplier in force.
func (runtime *Runtime) Speed() float64 {
	if runtime == nil || runtime.pace == nil {
		return 1
	}
	return runtime.pace.Speed()
}

// speed is what the VM asks before it takes a wait the guest asked for.
func (runtime *Runtime) speed() float64 { return runtime.Speed() }

// GuestElapsed is how much time has passed on the MIDlet's own clock, which is
// what its audio timeline is advanced against: a game running at twice the
// speed has to hear its music at twice the speed too.
func (runtime *Runtime) GuestElapsed() time.Duration {
	if runtime == nil || runtime.pace == nil {
		return 0
	}
	return runtime.pace.Now().Sub(runtime.paceStart)
}

// renewGuestSteps grants another step window while the MIDlet is running. See
// where it is installed for why a window rather than a ceiling.
func (runtime *Runtime) renewGuestSteps() error {
	switch runtime.State() {
	case StateDestroyed, StateError:
		return jvm.ErrStepLimit
	}
	if runtime.destroyExpired.Load() {
		return jvm.ErrStepLimit
	}
	return nil
}

// destroyWait is how long the destroyApp a closing session asks for may run,
// the ending every platform gives a title (backend.EndingBound). Past it no
// step window is renewed and the machine's waits and sleeps are let go, so the
// call ends and the session closes, storing what the title wrote as any
// ending does. A destroyApp that looped or waited for ever otherwise held
// the close for ever: a parked game a page had left, a server stopping, and an
// app reopened behind it waiting on that server.
var destroyWait = backend.EndingBound

// clockMillis is the millisecond timestamp RMS stamps stores with, and the one
// System.currentTimeMillis answers with. They are one clock on purpose: a
// title that sleeps against one and measures against another measures nonsense,
// and at any speed but the written one they would disagree.
func (runtime *Runtime) clockMillis() int64 {
	if runtime.now != nil {
		return runtime.now()
	}
	if runtime.pace != nil {
		return runtime.pace.Now().UnixMilli()
	}
	return time.Now().UnixMilli()
}

type Options struct {
	// DisableAuthentication opts out of automatic compatibility for diagnostics.
	DisableAuthentication bool
	JVM                   jvm.Options
	Framebuffer           backend.Framebuffer
	// SaveStore persists RMS record stores and com.xce.io files. Without one
	// they live only as long as the session.
	SaveStore backend.SaveStore
	// Speed is how fast the MIDlet runs against the wall. Zero and 1 are both
	// the speed it was written for; see Runtime.SetSpeed.
	Speed float64
}

type RuntimeSummary struct {
	Name      string          `json:"name"`
	MainClass string          `json:"mainClass"`
	State     LifecycleState  `json:"state"`
	Error     string          `json:"error,omitempty"`
	Display   *DisplaySummary `json:"display,omitempty"`
	// Callbacks that ended in an exception nothing caught. The session
	// survived them, and a sweep reading only the state would count a title
	// that fails every paint as one that plays. See uncaught.go.
	Uncaught      uint64 `json:"uncaught,omitempty"`
	UncaughtFirst string `json:"uncaught_first,omitempty"`
}

type DisplaySummary struct {
	CurrentClass string `json:"currentClass,omitempty"`
	Shown        bool   `json:"shown"`
	FullScreen   bool   `json:"fullScreen,omitempty"`
}

// Start constructs the manifest MIDlet and calls startApp through the backend
// event loop. Runtime-owned MIDP classes take precedence over classes bundled
// by the application.
func Start(archive *Archive, options Options) (*Runtime, error) {
	runtime, err := newRuntime(archive, options)
	if err != nil {
		return runtime, err
	}
	if err := runtime.dispatch("start", runtime.start); err != nil {
		return runtime, err
	}
	return runtime, nil
}

// newRuntime installs the same services for startup and detached restoration.
// It allocates no application object and runs no guest initializer or callback.
func newRuntime(archive *Archive, options Options) (*Runtime, error) {
	if archive == nil {
		return nil, fmt.Errorf("SKT archive is nil")
	}
	if archive.Script != nil {
		return nil, fmt.Errorf("SGS archives require StartScript instead of the Java runtime")
	}
	frameWidth, frameHeight, err := backend.ValidateFramebuffer(options.Framebuffer)
	if err != nil {
		return nil, fmt.Errorf("validate framebuffer: %w", err)
	}
	frameLength, err := backend.RGBAByteLength(frameWidth, frameHeight)
	if err != nil {
		return nil, fmt.Errorf("validate framebuffer: %w", err)
	}
	// The runtime libraries are declared on the VM below rather than loaded
	// from it, and a declared class outranks one an archive ships under the
	// same name, so a game cannot replace a platform class. Both libraries are
	// unconditional: every title this package runs is an SKT title, and one
	// that never touches com.skt.m simply never initializes those classes.
	source := jvm.ClassSources{archive}
	authentication := backend.AuthenticationOff
	if !options.DisableAuthentication {
		authentication = backend.AuthenticationUnsupported
		explicitHandset := wipic.ConfiguredSubscriberNumber() != ""
		classes := prepareAuthentication(archive, explicitHandset)
		switch {
		case len(classes) != 0 && explicitHandset:
			authentication = backend.AuthenticationGuestManaged
		case len(classes) != 0:
			source = jvm.ClassSources{classes, archive}
			authentication = backend.AuthenticationSKTLicense
		}
		if options.JVM.Logger != nil {
			options.JVM.Logger.Debug("authentication compatibility", "status", authentication, "classes", len(classes))
		}
	}
	fixes := archive.classSetFixes()
	switch {
	case fixes.mapYieldWait:
		options.JVM.WorkerIdle = mapWorkerIdle
	case fixes.saveListYieldWait:
		options.JVM.WorkerIdle = saveListWorkerIdle
	}
	if adapted := prepareTutorialCompatibility(archive, fixes); len(adapted) != 0 {
		source = append(jvm.ClassSources{adapted}, source...)
	}
	runtime := &Runtime{}
	observer := options.JVM.AsyncError
	options.JVM.AsyncError = func(err error) {
		runtime.stateMu.Lock()
		if runtime.asyncError == nil && runtime.state != StateDestroyed && runtime.state != StateError {
			runtime.asyncError = err
		}
		runtime.stateMu.Unlock()
		if observer != nil {
			observer(err)
		}
	}
	// A title's own thread is the game: it decodes its images, loads its world
	// and runs its frames, and it does that for as long as the title is up. So
	// the JVM's step limit is a window here rather than a ceiling, renewed
	// while this runtime is alive and refused once it is not — which makes
	// destroying the MIDlet the way a runaway guest stops, since a spinning
	// thread will not ask anything else. A caller that wants the ceiling back
	// installs its own hook.
	if options.JVM.RenewSteps == nil {
		options.JVM.RenewSteps = runtime.renewGuestSteps
	}
	// The class sets resumed through startApp start again there the thread
	// their pauseApp ended, which the handset VM they were written for
	// allowed; every other title gets the language's refusal.
	if fixes.resumeThroughStart {
		options.JVM.RestartableThreads = true
	}
	// These handsets' default charset is EUC-KR, and a title finds out through
	// its own text: `"…".getBytes()` handed to a renderer that indexes a glyph
	// table by the byte it was given. UTF-8 makes that index a different number
	// — an in-game menu died on `index 11034 for length 4700` drawing one label
	// while the labels beside it, byte arrays out of the title's own resources,
	// drew correctly. See "The default charset is the handset's" in docs/history/skt.md.
	if options.JVM.ByteDecoder == nil {
		options.JVM.ByteDecoder = backend.DecodeEUCKR
	}
	if options.JVM.ByteEncoder == nil {
		options.JVM.ByteEncoder = backend.EncodeEUCKR
	}
	// A MIDlet leaves through notifyDestroyed, but titles of this era call
	// System.exit on the way out of an error dialog or a quit menu. It means
	// the same thing here, so it lands on the same teardown.
	if options.JVM.Exit == nil {
		options.JVM.Exit = runtime.exit
	}
	// The guest's clock and the guest's waits are the two halves of the speed
	// setting, and the VM owns the waits. Both are installed here rather than
	// at the call sites so a Host that never sets a speed pays nothing: a nil
	// hook is the speed the game was written for.
	pace := backend.NewSpeedClock(nil)
	pace.SetSpeed(options.Speed)
	runtime.pace = pace
	if options.JVM.Speed == nil {
		options.JVM.Speed = runtime.speed
	}
	if options.JVM.Clock == nil {
		options.JVM.Clock = runtime.clockMillis
	}
	machine := jvm.New(source, options.JVM)
	if err := midp.DefineWithCanvasKeys(machine, archive.canvasKeys()); err != nil {
		return nil, err
	}
	if err := skvm.Define(machine); err != nil {
		return nil, err
	}
	// The WIPI Java surface is declared for every session rather than only for
	// a Jlet, because it is a class library: a MIDlet that names one of these
	// classes resolves it, and a class this runtime does not have is
	// `class not found` at the moment the title first touches it.
	if err := wipi.Define(machine, &runtime.vibrator); err != nil {
		return nil, err
	}
	*runtime = Runtime{
		authentication:     authentication,
		subscriberNumber:   wipic.SubscriberNumber(),
		pace:               pace,
		paceStart:          pace.Now(),
		Archive:            archive,
		VM:                 machine,
		events:             backend.NewEventLoop(backend.EventLoopOptions{}),
		logger:             options.JVM.Logger,
		state:              StateCreated,
		framebuffer:        options.Framebuffer,
		frameWidth:         frameWidth,
		frameHeight:        frameHeight,
		legacyClip:         fixes.inclusiveSetClip,
		resumeWithoutStart: fixes.resumeWithoutStart,
		resumeThroughStart: fixes.resumeThroughStart,
		canvasNameForm:     fixes.canvasNameForm,
		frameRGBA:          make([]byte, frameLength),
		fullScreen:         make(map[*jvm.Object]bool),
		fonts:              make(map[fontKey]*jvm.Object),
		saveStore:          options.SaveStore,
	}
	for index := 3; index < len(runtime.frameRGBA); index += 4 {
		runtime.frameRGBA[index] = 0xff
	}
	if options.Framebuffer != nil {
		runtime.checkpointSurface = &javaCheckpointFramebuffer{output: options.Framebuffer, width: frameWidth, height: frameHeight}
		runtime.framebuffer = runtime.checkpointSurface
	}

	if archive.Descriptor.EZJava {
		if err := runtime.defineMMPP(); err != nil {
			return runtime, runtime.fail("register MMPP classes", err)
		}
	}
	isMIDlet, err := machine.IsSubclassOf(archive.Descriptor.MainClass, midp.MIDletClass)
	if err != nil {
		return runtime, runtime.fail("validate", fmt.Errorf("main class: %w", err))
	}
	if !isMIDlet {
		return runtime, runtime.fail("validate", fmt.Errorf("main class does not extend %s", midp.MIDletClass))
	}
	// Which of the two application classes this archive carries decides what
	// the display objects are called for the rest of the session. See wipi.go.
	isJlet, err := wipi.IsJlet(machine, archive.Descriptor.MainClass)
	if err != nil {
		return runtime, runtime.fail("validate", fmt.Errorf("main class: %w", err))
	}
	runtime.jlet = isJlet
	if err := runtime.registerMIDletNatives(); err != nil {
		return runtime, runtime.fail("register MIDP services", err)
	}
	if err := runtime.registerRecordStoreNatives(); err != nil {
		return runtime, runtime.fail("register RMS services", err)
	}
	if err := runtime.registerHighLevelNatives(); err != nil {
		return runtime, runtime.fail("register high-level MIDP services", err)
	}
	if err := runtime.registerConnectorNatives(); err != nil {
		return runtime, runtime.fail("register MIDP connection services", err)
	}
	if err := runtime.registerSKVMNatives(); err != nil {
		return runtime, runtime.fail("register SKVM services", err)
	}
	if err := runtime.registerWIPINatives(); err != nil {
		return runtime, runtime.fail("register WIPI Java services", err)
	}
	return runtime, nil
}

// A pauseApp can signal its worker to exit and return before the worker
// wakes. Its next startApp may check isAlive before restarting the same thread.
const pauseWorkerGrace = 100 * time.Millisecond

func (runtime *Runtime) Pause() error {
	runtime.dispatchMu.Lock()
	defer runtime.dispatchMu.Unlock()
	if runtime.resumeWorkers != nil {
		return nil
	}
	err := runtime.dispatchLocked("pause", func() error {
		if runtime.State() == StatePaused { // The MIDlet already called notifyPaused.
			return nil
		}
		return runtime.pause()
	})
	runtime.suspendWorkers(pauseWorkerGrace)
	return err
}

func (runtime *Runtime) Resume() error {
	runtime.dispatchMu.Lock()
	defer runtime.dispatchMu.Unlock()
	suspended := runtime.wakeWorkers()
	return runtime.dispatchLocked("resume", func() error {
		if suspended {
			if runtime.State() == StateActive { // pauseApp queued resumeRequest.
				return nil
			}
			// These revisions stop their loops in pauseApp and restart them
			// in startApp. A slowed sleep can outlast the host's pause grace.
			if runtime.resumeThroughStart && runtime.startCompleted && runtime.State() == StatePaused {
				if err := runtime.VM.WaitForWorkers(backend.WaitBound); err != nil {
					return fmt.Errorf("wait for paused workers before startApp: %w", err)
				}
			}
		}
		return runtime.resume(true)
	})
}

func (runtime *Runtime) suspendWorkers(grace time.Duration) {
	if runtime.resumeWorkers != nil {
		return
	}
	if state := runtime.State(); state == StateActive || state == StatePaused {
		runtime.resumeWorkers = runtime.VM.SuspendThreads(grace)
	}
}

func (runtime *Runtime) wakeWorkers() bool {
	if runtime.resumeWorkers == nil {
		return false
	}
	runtime.resumeWorkers()
	runtime.resumeWorkers = nil
	return true
}

func (runtime *Runtime) Destroy(unconditional bool) error {
	return runtime.dispatch("destroy", func() error {
		state := runtime.State()
		if state != StateActive && state != StatePaused {
			return runtime.invalidState("destroy", state)
		}
		argument := int32(0)
		if unconditional {
			argument = 1
			expire := time.AfterFunc(destroyWait, func() {
				runtime.destroyExpired.Store(true)
				runtime.endAudioWaits()
				runtime.VM.Close()
			})
			defer expire.Stop()
		}
		if _, err := runtime.VM.InvokeVirtual(runtime.MIDlet, "destroyApp", "(Z)V", jvm.IntValue(argument)); err != nil {
			if runtime.isStateChangeException(err) {
				if !unconditional {
					if runtime.logger != nil {
						runtime.logger.Debug("MIDlet refused conditional destroy", "state", state, "error", err)
					}
					return fmt.Errorf("%w: %w", ErrMIDletDestroyRefused, err)
				}
				if runtime.logger != nil {
					runtime.logger.Debug("ignoring MIDletStateChangeException from unconditional destroy", "error", err)
				}
				runtime.transition("destroy", StateDestroyed)
				return nil
			}
			if runtime.isRuntimeException(err) {
				if runtime.logger != nil {
					runtime.logger.Debug("ignoring RuntimeException from destroyApp", "unconditional", unconditional, "error", err)
				}
				runtime.transition("destroy after RuntimeException", StateDestroyed)
				return nil
			}
			return runtime.fail("destroy", err)
		}
		runtime.transition("destroy", StateDestroyed)
		return nil
	})
}

// RunPending drains notifications posted by MIDlet native methods outside an
// existing host event callback. It is also the pass a serial Runnable is due
// on, which is what paces a frame loop written as a Runnable that re-queues
// itself.
func (runtime *Runtime) RunPending() error {
	return runtime.RunPendingWithYield(nil)
}

// RunPendingWithYield schedules foreground bytecode for this pass only.
func (runtime *Runtime) RunPendingWithYield(yield func()) error {
	runtime.dispatchMu.Lock()
	defer runtime.dispatchMu.Unlock()
	runtime.dispatchYield = yield
	defer func() { runtime.dispatchYield = nil }()
	if runtime.wakeWorkers() {
		defer runtime.suspendWorkers(0)
	}
	runtime.stateMu.RLock()
	pending, previous, state := runtime.asyncError, runtime.lastError, runtime.state
	runtime.stateMu.RUnlock()
	if state == StateError && previous != nil {
		return previous
	}
	if pending != nil {
		err := runtime.fail("background thread", pending)
		runtime.endAudioWaits()
		return err
	}
	if err := runtime.postDeferredPaint(); err != nil {
		return err
	}
	if err := runtime.drainPlayerEvents(); err != nil {
		return runtime.fail("deliver Player events", err)
	}
	if err := runtime.postNextSerialRunnable(); err != nil {
		return err
	}
	if err := runtime.runEvents(); err != nil {
		return err
	}
	// A title that draws through the vendor's direct display pushes whenever
	// it likes; this is where those pushes become one picture.
	if err := runtime.presentRefresh(); err != nil {
		return err
	}
	// Frozen values are rewritten after the game has run and painted, so a
	// cheat wins over whatever the game just wrote rather than being written
	// over by it.
	return runtime.serviceCheat()
}

func (runtime *Runtime) State() LifecycleState {
	runtime.stateMu.RLock()
	defer runtime.stateMu.RUnlock()
	return runtime.state
}

func (runtime *Runtime) AppProperty(name string) (string, bool) {
	return runtime.Archive.Descriptor.Property(name)
}

func (runtime *Runtime) Summary() RuntimeSummary {
	runtime.stateMu.RLock()
	summary := RuntimeSummary{
		Name:      runtime.Archive.Descriptor.Name,
		MainClass: runtime.Archive.Descriptor.MainClass,
		State:     runtime.state,
	}
	if runtime.lastError != nil {
		summary.Error = runtime.lastError.Error()
	}
	runtime.stateMu.RUnlock()

	runtime.displayMu.RLock()
	if runtime.display != nil {
		display := &DisplaySummary{Shown: summary.State == StateActive && runtime.currentDisplayable != nil}
		if runtime.currentDisplayable != nil {
			display.CurrentClass = runtime.currentDisplayable.ClassName
			display.FullScreen = runtime.fullScreen[runtime.currentDisplayable]
		}
		summary.Display = display
	}
	runtime.displayMu.RUnlock()
	summary.Uncaught, summary.UncaughtFirst = runtime.UncaughtCallbacks()
	return summary
}

func (runtime *Runtime) start() error {
	if state := runtime.State(); state != StateCreated {
		return runtime.invalidState("start", state)
	}
	instance, err := runtime.VM.NewObject(runtime.Archive.Descriptor.MainClass, "()V")
	if err != nil {
		return runtime.fail("create", err)
	}
	runtime.MIDlet = instance
	return runtime.resume(false)
}

func (runtime *Runtime) pause() error {
	if state := runtime.State(); state != StateActive {
		return runtime.invalidState("pause", state)
	}
	if _, err := runtime.VM.InvokeVirtual(runtime.MIDlet, "pauseApp", "()V"); err != nil {
		if runtime.isRuntimeException(err) {
			return runtime.destroyAfterRuntimeException("pause", err)
		}
		return runtime.fail("pause", err)
	}
	runtime.transition("pause", StatePaused)
	return nil
}

func (runtime *Runtime) resume(requirePaused bool) error {
	state := runtime.State()
	if requirePaused && state != StatePaused {
		return runtime.invalidState("resume", state)
	}
	if !requirePaused && state != StateCreated {
		return runtime.invalidState("start", state)
	}
	// The class sets that select skt.resume_without_start are made active
	// with no callback at all. A second startApp would build another Canvas
	// and worker beside the ones their pauseApp leaves alive, which is why the
	// rule was made; every title but those of skt.resume_through_start is
	// resumed without one now (resumeStarted), and what still sets these
	// apart is that they get neither the resumeApp nor the repaint
	// resumeStarted adds: calling nothing is the resume they were found to
	// play on with. A deferred initial start is still retried through the
	// real callback.
	if requirePaused && runtime.startCompleted && runtime.resumeWithoutStart && !runtime.jlet {
		if runtime.logger != nil {
			runtime.logger.Debug("preserving MIDlet instance on resume")
		}
		runtime.transition("resume", StateActive)
		return nil
	}
	// The class sets written for MIDP's reactivation are resumed as MIDP has
	// it, through the startApp below, which starts again the thread their
	// pauseApp ended (resumeThroughStart).
	if requirePaused && runtime.startCompleted && !runtime.resumeThroughStart {
		return runtime.resumeStarted()
	}
	action := "resume"
	if state == StateCreated {
		action = "start"
	}
	// **A Jlet is active before its startApp runs, and a MIDlet is not.** MIDP
	// says a MIDlet enters the active state when startApp returns; the WIPI
	// specification says the opposite in as many words — a Jlet becomes active
	// the moment it is created — and one title depends on it, pushing its card
	// from inside startApp and then spinning on `isShown` until the card is up.
	// On the MIDlet rule that spin runs on the thread that would have to leave
	// startApp for it to become true, so it never ends.
	if runtime.jlet {
		runtime.transition(action, StateActive)
	}
	if _, err := runtime.VM.InvokeVirtual(runtime.MIDlet, "startApp", "()V"); err != nil {
		if runtime.isStateChangeException(err) {
			runtime.transition(action+" deferred", StatePaused)
			if runtime.logger != nil {
				runtime.logger.Debug("MIDlet deferred startApp", "action", action, "error", err)
			}
			return nil
		}
		if runtime.isRuntimeException(err) {
			return runtime.destroyAfterRuntimeException(action, err)
		}
		return runtime.fail(action, err)
	}
	runtime.startCompleted = true
	runtime.transition(action, StateActive)
	return nil
}

// resumeStarted brings back a title whose start completed: through its
// resumeApp, when it is a Jlet or a MIDlet that declares one, and never
// through a second startApp.
//
// **SKT resumed a title, it did not start it again.** A WIPI Jlet is resumed
// through resumeApp, as KTF and LGT resume theirs; running its startApp again
// left a Jlet whose pauseApp stopped its timer standing still for good. MIDP
// reactivates a MIDlet through startApp, but the SKT titles were not written
// for that: 56 of the 93 local MIDlets declare a resumeApp of their own, which
// MIDP has no use for, six of them answering pauseApp's hideNotify with a
// showNotify there, and a second startApp starts a thread it already started,
// builds a second game beside the first, or ends the title. See
// docs/history/skt.md#skt-resume-2026-11-10.
//
// **The screen is drawn again once the title is back**, as a handset redrew
// it after whatever had covered it; the second startApp did that by setting
// its Canvas current again. Two titles depend on it: one's resumeApp marks its
// screen for a redraw that only a paint carries out, and another's game thread
// waits for the notify its paint ends with. A title about to draw anyway — a
// paint already queued, or a serial call its frame loop hands itself back
// through — is not asked for another: a handset's repaint joined the pending
// one, but a second paint here starts a second such loop beside the first, and
// one title then ran at double rate. The paint resets the screen Graphics that
// a title may be drawing through from its own thread at that moment, which
// races as two threads drawing at once do (screenGraphics).
func (runtime *Runtime) resumeStarted() error {
	runtime.transition("resume", StateActive)
	if runtime.jlet || runtime.VM.HasMethodBody(runtime.MIDlet.ClassName, "resumeApp", "()V") {
		// resumeApp is not MIDP's lifecycle, so an exception nothing caught
		// ends that callback and the title goes on, as one from a Jlet's
		// resumeApp does on LGT (absorbUncaughtCallback). One title's
		// resumeApp does what it has to and then calls notify without
		// holding the monitor.
		if err := runtime.guestCallback("resume", runtime.MIDlet, "resumeApp", "()V"); err != nil {
			return runtime.fail("resume", err)
		}
	}
	runtime.displayMu.RLock()
	current := runtime.currentDisplayable
	drawing := runtime.paintQueued || len(runtime.pendingSerial) > 0 || runtime.runningSerial
	runtime.displayMu.RUnlock()
	if drawing {
		return nil
	}
	return runtime.repaintNewCurrentCanvas(current)
}

func (runtime *Runtime) dispatch(name string, handler func() error) error {
	runtime.dispatchMu.Lock()
	defer runtime.dispatchMu.Unlock()
	return runtime.dispatchLocked(name, handler)
}

// dispatchLocked lets a Host key keep pad ownership and all derived callbacks
// in the same operation, including with a checkpoint requested concurrently.
func (runtime *Runtime) dispatchLocked(name string, handler func() error) error {
	// An explicit callback (including destroyApp or a restored key release)
	// may need a monitor owned by a worker. A surviving parked MIDlet gets
	// its suspension back when the callback and queued notifications finish.
	if runtime.wakeWorkers() {
		defer runtime.suspendWorkers(0)
	}
	if err := runtime.events.Post(name, handler); err != nil {
		return runtime.fail("queue "+name, err)
	}
	err := runtime.runEvents()
	// A lifecycle action is a Host pass too, and it is the only one some
	// titles get: one that draws its notice through the direct display and
	// then leaves does all of it inside startApp, and a Host that stops
	// ticking a destroyed MIDlet would never show the notice. See
	// presentRefresh.
	if presentErr := runtime.presentRefresh(); err == nil {
		err = presentErr
	}
	return err
}

func (runtime *Runtime) runEvents() error {
	err := runtime.events.Run()
	if errors.Is(err, ErrMIDletDestroyRefused) {
		return err
	}
	if err != nil && !runtime.isRecordedFailure(err) {
		return runtime.fail("run event loop", err)
	}
	return err
}

func (runtime *Runtime) isStateChangeException(err error) bool {
	return runtime.VM.IsGuestException(err, midp.MIDletStateChangeExceptionClass)
}

func (runtime *Runtime) isRuntimeException(err error) bool {
	return runtime.VM.IsGuestException(err, jvm.RuntimeExceptionClass)
}

// destroyAfterRuntimeException applies the MIDP AMS policy for unchecked
// startApp and pauseApp failures: offer destroyApp(true) one cleanup attempt,
// then enter Destroyed while preserving the original callback diagnostic.
func (runtime *Runtime) destroyAfterRuntimeException(action string, cause error) error {
	failure := runtime.lifecycleFailure(action, cause)
	_, cleanupErr := runtime.VM.InvokeVirtual(runtime.MIDlet, "destroyApp", "(Z)V", jvm.IntValue(1))
	if cleanupErr != nil && !runtime.isStateChangeException(cleanupErr) && !runtime.isRuntimeException(cleanupErr) {
		combined := errors.Join(failure, fmt.Errorf("forced destroy cleanup after %s: %w", action, cleanupErr))
		runtime.recordFailure("cleanup after "+action, cleanupErr, combined, StateError)
		return combined
	}
	if cleanupErr != nil && runtime.logger != nil {
		runtime.logger.Debug("ignoring guest exception from forced destroy cleanup", "action", action, "error", cleanupErr)
	}
	runtime.recordFailure(action, cause, failure, StateDestroyed)
	return failure
}

func (runtime *Runtime) registerMIDletNatives() error {
	registrations := []struct {
		class      string
		name       string
		descriptor string
		method     jvm.NativeMethod
	}{
		{midp.MIDletClass, "getAppProperty", "(Ljava/lang/String;)Ljava/lang/String;", runtime.getAppProperty},
		{"java/lang/System", "getProperty", "(Ljava/lang/String;)Ljava/lang/String;", runtime.getSystemProperty},
		{midp.MIDletClass, "notifyPaused", "()V", runtime.notifyPaused},
		{midp.MIDletClass, "notifyDestroyed", "()V", runtime.notifyDestroyed},
		{midp.MIDletClass, "resumeRequest", "()V", runtime.resumeRequest},
		{midp.DisplayClass, "getDisplay", "(Ljavax/microedition/midlet/MIDlet;)Ljavax/microedition/lcdui/Display;", runtime.getDisplay},
		{midp.DisplayClass, "getCurrent", "()Ljavax/microedition/lcdui/Displayable;", runtime.getCurrentDisplayable},
		{midp.DisplayClass, "setCurrent", "(Ljavax/microedition/lcdui/Displayable;)V", runtime.setCurrentDisplayable},
		{midp.DisplayClass, "callSerially", "(Ljava/lang/Runnable;)V", runtime.callSeriallyRunnable},
		{midp.DisplayableClass, "getWidth", "()I", runtime.getDisplayableWidth},
		{midp.DisplayableClass, "getHeight", "()I", runtime.getDisplayableHeight},
		{midp.DisplayableClass, "isShown", "()Z", runtime.isDisplayableShown},
		{midp.CanvasClass, "repaint", "(IIII)V", runtime.repaintCanvas},
		{midp.CanvasClass, "serviceRepaints", "()V", runtime.serviceCanvasRepaints},
		{midp.CanvasClass, "getKeyCode", "(I)I", runtime.getCanvasKeyCode},
		{midp.CanvasClass, "getKeyName", "(I)Ljava/lang/String;", runtime.getCanvasKeyName},
		{midp.CanvasClass, "setFullScreenMode", "(Z)V", runtime.setCanvasFullScreenMode},
		{midp.FontClass, "getDefaultFont", "()Ljavax/microedition/lcdui/Font;", runtime.getDefaultFont},
		{midp.FontClass, "getFont", "(I)Ljavax/microedition/lcdui/Font;", runtime.getFontBySpecifier},
		{midp.FontClass, "getFont", "(III)Ljavax/microedition/lcdui/Font;", runtime.getFontByAttributes},
		{midp.FontClass, "getFace", "()I", runtime.getFontFace},
		{midp.FontClass, "getStyle", "()I", runtime.getFontStyle},
		{midp.FontClass, "getSize", "()I", runtime.getFontSize},
		{midp.FontClass, "isPlain", "()Z", runtime.isFontPlain},
		{midp.FontClass, "isBold", "()Z", runtime.isFontBold},
		{midp.FontClass, "isItalic", "()Z", runtime.isFontItalic},
		{midp.FontClass, "isUnderlined", "()Z", runtime.isFontUnderlined},
		{midp.FontClass, "getHeight", "()I", runtime.getFontHeight},
		{midp.FontClass, "getBaselinePosition", "()I", runtime.getFontBaseline},
		{midp.FontClass, "charWidth", "(C)I", runtime.getFontCharWidth},
		{midp.FontClass, "charsWidth", "([CII)I", runtime.getFontCharsWidth},
		{midp.FontClass, "stringWidth", "(Ljava/lang/String;)I", runtime.getFontStringWidth},
		{midp.FontClass, "substringWidth", "(Ljava/lang/String;II)I", runtime.getFontSubstringWidth},
		{midp.GraphicsClass, "setColor", "(I)V", runtime.setGraphicsColor},
		{midp.GraphicsClass, "setColor", "(III)V", runtime.setGraphicsColorRGB},
		{midp.GraphicsClass, "setGrayScale", "(I)V", runtime.setGraphicsGrayScale},
		{midp.GraphicsClass, "setStrokeStyle", "(I)V", runtime.setGraphicsStrokeStyle},
		{midp.GraphicsClass, "getStrokeStyle", "()I", runtime.getGraphicsStrokeStyle},
		{midp.GraphicsClass, "getColor", "()I", runtime.getGraphicsColor},
		{midp.GraphicsClass, "getFont", "()Ljavax/microedition/lcdui/Font;", runtime.getGraphicsFont},
		{midp.GraphicsClass, "setFont", "(Ljavax/microedition/lcdui/Font;)V", runtime.setGraphicsFont},
		{midp.GraphicsClass, "setClip", "(IIII)V", runtime.setGraphicsClip},
		{midp.GraphicsClass, "reset", "()V", runtime.resetGraphics},
		{midp.GraphicsClass, "clipRect", "(IIII)V", runtime.clipGraphicsRect},
		{midp.GraphicsClass, "getClipX", "()I", runtime.getGraphicsClipX},
		{midp.GraphicsClass, "getClipY", "()I", runtime.getGraphicsClipY},
		{midp.GraphicsClass, "getClipWidth", "()I", runtime.getGraphicsClipWidth},
		{midp.GraphicsClass, "getClipHeight", "()I", runtime.getGraphicsClipHeight},
		{midp.GraphicsClass, "translate", "(II)V", runtime.translateGraphics},
		{midp.GraphicsClass, "getTranslateX", "()I", runtime.getGraphicsTranslateX},
		{midp.GraphicsClass, "getTranslateY", "()I", runtime.getGraphicsTranslateY},
		{midp.GraphicsClass, "fillRect", "(IIII)V", runtime.fillGraphicsRect},
		{midp.GraphicsClass, "drawLine", "(IIII)V", runtime.drawGraphicsLine},
		{midp.GraphicsClass, "drawRect", "(IIII)V", runtime.drawGraphicsRect},
		// The curve pairs. A MIDlet reaching one of these used to fail to
		// resolve the method at all, which ends the title rather than drawing
		// the wrong shape.
		{midp.GraphicsClass, "fillRoundRect", "(IIIIII)V", runtime.graphicsCurve(curve.FillRoundRectWithin, false)},
		{midp.GraphicsClass, "drawRoundRect", "(IIIIII)V", runtime.graphicsCurve(curve.DrawRoundRectWithin, true)},
		{midp.GraphicsClass, "fillArc", "(IIIIII)V", runtime.graphicsCurve(curve.FillArcWithin, false)},
		{midp.GraphicsClass, "drawArc", "(IIIIII)V", runtime.graphicsCurve(curve.DrawArcWithin, true)},
		{midp.GraphicsClass, "drawImage", "(Ljavax/microedition/lcdui/Image;III)V", runtime.drawGraphicsImage},
		{midp.GraphicsClass, "drawRegion", "(Ljavax/microedition/lcdui/Image;IIIIIIII)V", runtime.drawGraphicsRegion},
		{midp.GraphicsClass, "drawRGB", "([IIIIIIIZ)V", runtime.drawGraphicsRGB},
		{midp.GraphicsClass, "drawChar", "(CIII)V", runtime.drawGraphicsChar},
		{midp.GraphicsClass, "drawChars", "([CIIIII)V", runtime.drawGraphicsChars},
		{midp.GraphicsClass, "drawString", "(Ljava/lang/String;III)V", runtime.drawGraphicsString},
		{midp.GraphicsClass, "drawSubstring", "(Ljava/lang/String;IIIII)V", runtime.drawGraphicsSubstring},
		{midp.ImageClass, "createImage", "(II)Ljavax/microedition/lcdui/Image;", runtime.createMutableImage},
		{midp.ImageClass, "createImage", "(Ljavax/microedition/lcdui/Image;)Ljavax/microedition/lcdui/Image;", runtime.createImageCopy},
		{midp.ImageClass, "createImage", "(Ljavax/microedition/lcdui/Image;IIIII)Ljavax/microedition/lcdui/Image;", runtime.createImageRegion},
		{midp.ImageClass, "createImage", "(Ljava/lang/String;)Ljavax/microedition/lcdui/Image;", runtime.createImageFromResource},
		{midp.ImageClass, "createImage", "([BII)Ljavax/microedition/lcdui/Image;", runtime.createImageFromBytes},
		{midp.ImageClass, "createRGBImage", "([IIIZ)Ljavax/microedition/lcdui/Image;", runtime.createRGBImage},
		{midp.ImageClass, "getGraphics", "()Ljavax/microedition/lcdui/Graphics;", runtime.getImageGraphics},
		{midp.ImageClass, "getWidth", "()I", runtime.getImageWidth},
		{midp.ImageClass, "getHeight", "()I", runtime.getImageHeight},
		{midp.ImageClass, "isMutable", "()Z", runtime.isImageMutable},
		{midp.ImageClass, "getRGB", "([IIIIIII)V", runtime.getImageRGB},
		{jvm.ClassClass, "getResourceAsStream", "(Ljava/lang/String;)Ljava/io/InputStream;", runtime.getResourceAsStream},
	}
	for _, registration := range registrations {
		if err := runtime.registerNative(registration.class, registration.name, registration.descriptor, registration.method); err != nil {
			return fmt.Errorf("register %s.%s%s: %w", registration.class, registration.name, registration.descriptor, err)
		}
	}
	return nil
}

func (runtime *Runtime) getDisplay(vm *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	owner, err := referenceArgument(arguments, 0)
	if err != nil {
		return jvm.VoidValue(), err
	}
	if owner == nil {
		return jvm.VoidValue(), newGuestException("java/lang/NullPointerException", "Display.getDisplay MIDlet is null")
	}
	isMIDlet, err := vm.IsSubclassOf(owner.ClassName, midp.MIDletClass)
	if err != nil {
		return jvm.VoidValue(), fmt.Errorf("validate Display owner: %w", err)
	}
	if !isMIDlet {
		return jvm.VoidValue(), fmt.Errorf("Display owner %s is not a MIDlet", owner.ClassName)
	}

	runtime.displayMu.Lock()
	defer runtime.displayMu.Unlock()
	if runtime.displayOwner != nil && runtime.displayOwner != owner {
		return jvm.VoidValue(), fmt.Errorf("Display belongs to another MIDlet instance")
	}
	if runtime.display == nil {
		runtime.display = &jvm.Object{ClassName: midp.DisplayClass, Fields: make(map[string]jvm.Value)}
	}
	// The WIPI factory can create the shared display before MIDP requests it.
	// Its first MIDP lookup still establishes ownership for later lookups.
	runtime.displayOwner = owner
	return jvm.ReferenceValue(runtime.display), nil
}

func (runtime *Runtime) getCurrentDisplayable(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	if err := runtime.validateDisplayReceiver(arguments); err != nil {
		return jvm.VoidValue(), err
	}
	runtime.displayMu.RLock()
	current := runtime.currentDisplayable
	runtime.displayMu.RUnlock()
	return jvm.ReferenceValue(current), nil
}

func (runtime *Runtime) setCurrentDisplayable(vm *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	if err := runtime.validateDisplayReceiver(arguments); err != nil {
		return jvm.VoidValue(), err
	}
	next, err := referenceArgument(arguments, 1)
	if err != nil {
		return jvm.VoidValue(), err
	}
	if next == nil {
		return jvm.VoidValue(), nil
	}
	isDisplayable, err := vm.IsSubclassOf(next.ClassName, midp.DisplayableClass)
	if err != nil {
		return jvm.VoidValue(), fmt.Errorf("validate current Displayable: %w", err)
	}
	if !isDisplayable {
		return jvm.VoidValue(), fmt.Errorf("current object %s is not a Displayable", next.ClassName)
	}

	runtime.displayMu.Lock()
	runtime.pendingDisplayable = next
	if runtime.displayUpdateQueued {
		runtime.displayMu.Unlock()
		return jvm.VoidValue(), nil
	}
	err = runtime.events.Post("Display.setCurrent", runtime.applyCurrentDisplayable)
	if err != nil {
		runtime.pendingDisplayable = nil
		runtime.displayMu.Unlock()
		return jvm.VoidValue(), fmt.Errorf("queue current Displayable: %w", err)
	}
	runtime.displayUpdateQueued = true
	runtime.displayMu.Unlock()
	return jvm.VoidValue(), nil
}

func (runtime *Runtime) applyCurrentDisplayable() error {
	runtime.displayMu.Lock()
	previous := runtime.currentDisplayable
	next := runtime.pendingDisplayable
	runtime.currentDisplayable = next
	if previous != next {
		runtime.displayRevision++
	}
	runtime.pendingDisplayable = nil
	runtime.displayUpdateQueued = false
	runtime.displayMu.Unlock()
	if runtime.logger != nil {
		runtime.logger.Debug("MIDP current Displayable changed", "from", objectClass(previous), "to", objectClass(next))
	}
	if err := runtime.notifyDisplayableChanged(previous, next); err != nil {
		return err
	}
	return runtime.repaintNewCurrentCanvas(next)
}

// A Canvas is told when it is shown
//
// MIDP calls `hideNotify` on the Canvas leaving the screen and `showNotify` on
// the one arriving, and it calls the second one *before* the first paint. That
// is not decoration: a Canvas has no constructor moment late enough to know it
// is about to be seen, so the callback is where a title puts the work it must
// do once per appearance — and the shape this found is a title that loads its
// first picture there and counts paints from it.
//
// Its `showNotify` sets a paint counter to a value only that callback
// produces, and the paint that sees that value is the one that reads its
// opening picture out of the archive; every later paint draws the picture the
// counter says it has. With no `showNotify` the counter never takes that
// value, the load never runs, and the first paint that wants the picture is
// handed a null. The paint that throws is one this platform absorbs — see
// uncaught.go — but the *title* loses more than a frame: its own paint ends
// with the `notify` its drawing thread is waiting for, and a throw before that
// point leaves the thread waiting for a paint nothing will ask for again. One
// missing callback stops the whole title, silently, several calls away from
// itself.
//
// **These run before the paint is queued**, which is the order the
// specification gives and the order that title depends on. A throw out of one
// is absorbed the way any other guest callback's is: a `showNotify` that
// failed is a callback that did not happen, not a session that ends.
func (runtime *Runtime) notifyDisplayableChanged(previous, next *jvm.Object) error {
	if previous == next {
		return nil
	}
	if err := runtime.notifyCanvasVisibility(previous, "hideNotify"); err != nil {
		return err
	}
	return runtime.notifyCanvasVisibility(next, "showNotify")
}

func (runtime *Runtime) notifyCanvasVisibility(canvas *jvm.Object, callback string) error {
	if canvas == nil {
		return nil
	}
	isCanvas, err := runtime.VM.IsSubclassOf(canvas.ClassName, midp.CanvasClass)
	if err != nil {
		return fmt.Errorf("validate Canvas for %s: %w", callback, err)
	}
	if !isCanvas {
		return nil
	}
	_, err = runtime.VM.InvokeVirtual(canvas, callback, "()V")
	return runtime.absorbUncaughtCallback(callback+" on Canvas "+canvas.ClassName, err)
}

// maxPendingSerialRunnables bounds the callSerially queue. A game hands the
// event loop one Runnable at a time; a queue this long means the application
// is producing them faster than any pass can run them, and the archive is
// untrusted input.
const maxPendingSerialRunnables = 256

// callSeriallyRunnable queues a Runnable to run on the event loop after the
// repaints already on it, which is what MIDP promises. It is queued rather
// than posted, and RunPending takes one per pass.
//
// The distinction matters as much here as it does on the WIPI path. A frame
// loop is commonly written as a Runnable that draws and hands itself back to
// callSerially; posting it straight onto the event loop means it re-queues
// itself inside the same drain, the loop never empties, and the run ends on
// the events-per-run limit instead of a frame. One per pass makes the next one
// a Host frame away.
func (runtime *Runtime) callSeriallyRunnable(vm *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	if err := runtime.validateDisplayReceiver(arguments); err != nil {
		return jvm.VoidValue(), err
	}
	runnable, err := referenceArgument(arguments, 1)
	if err != nil {
		return jvm.VoidValue(), err
	}
	if runnable == nil {
		return jvm.VoidValue(), newGuestException("java/lang/NullPointerException", "Display.callSerially Runnable is null")
	}
	if !vm.IsInstance(runnable, jvm.RunnableClass) {
		return jvm.VoidValue(), fmt.Errorf("serial object %s is not a Runnable", runnable.ClassName)
	}
	runtime.displayMu.Lock()
	defer runtime.displayMu.Unlock()
	if len(runtime.pendingSerial) >= maxPendingSerialRunnables {
		return jvm.VoidValue(), fmt.Errorf("pending serial Runnable count exceeds %d", maxPendingSerialRunnables)
	}
	runtime.pendingSerial = append(runtime.pendingSerial, runnable)
	return jvm.VoidValue(), nil
}

// postNextSerialRunnable moves at most one queued Runnable onto the event loop.
func (runtime *Runtime) postNextSerialRunnable() error {
	runtime.displayMu.Lock()
	if len(runtime.pendingSerial) == 0 || runtime.State() != StateActive {
		runtime.displayMu.Unlock()
		return nil
	}
	runnable := runtime.pendingSerial[0]
	runtime.pendingSerial = runtime.pendingSerial[1:]
	runtime.displayMu.Unlock()

	err := runtime.events.Post("Display.callSerially", func() error {
		runtime.displayMu.Lock()
		runtime.runningSerial = true
		runtime.displayMu.Unlock()
		defer func() {
			runtime.displayMu.Lock()
			runtime.runningSerial = false
			runtime.displayMu.Unlock()
		}()
		_, err := runtime.VM.InvokeVirtualWithYield(runnable, "run", "()V", runtime.dispatchYield)
		return runtime.absorbUncaughtCallback("serial Runnable "+runnable.ClassName, err)
	})
	if err != nil {
		return runtime.fail("queue serial Runnable", err)
	}
	return nil
}

func (runtime *Runtime) isDisplayableShown(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	displayable, err := referenceArgument(arguments, 0)
	if err != nil {
		return jvm.VoidValue(), err
	}
	if displayable == nil {
		return jvm.VoidValue(), newGuestException("java/lang/NullPointerException", "Displayable receiver is null")
	}
	runtime.displayMu.RLock()
	shown := runtime.currentDisplayable == displayable
	runtime.displayMu.RUnlock()
	if shown && runtime.State() == StateActive {
		return jvm.IntValue(1), nil
	}
	return jvm.IntValue(0), nil
}

func (runtime *Runtime) validateDisplayReceiver(arguments []jvm.Value) error {
	receiver, err := referenceArgument(arguments, 0)
	if err != nil {
		return err
	}
	if receiver == nil {
		return newGuestException("java/lang/NullPointerException", "Display receiver is null")
	}
	runtime.displayMu.RLock()
	display := runtime.display
	runtime.displayMu.RUnlock()
	if display == nil || receiver != display {
		return fmt.Errorf("invalid Display receiver")
	}
	return nil
}

func (runtime *Runtime) getAppProperty(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	if err := validateMIDletReceiver(arguments); err != nil {
		return jvm.VoidValue(), err
	}
	key, err := javaString(arguments, 1)
	if err != nil {
		return jvm.VoidValue(), fmt.Errorf("app property key: %w", err)
	}
	value, ok := runtime.AppProperty(key)
	if !ok {
		return jvm.ReferenceValue(nil), nil
	}
	return jvm.ReferenceValue(&jvm.Object{ClassName: "java/lang/String", Native: value}), nil
}

// systemProperties is what MIDP guarantees System.getProperty answers. A game
// reads them to decide what its host can do, so each one states what this
// runtime actually is rather than impersonating a handset: naming a real
// device would invite a title to take a path written for that device's quirks.
// The profile and configuration are the levels the class surface implements.
// The `m.` names below are the handset facts an SKT title reads through the
// same call. They are answered because a missing one is not read as "unknown":
// a title compares the vendor string against the one device it has a workaround
// for, and a null there throws inside the constructor that would have started
// its game thread. The MIDlet still reaches startApp, still shows a Canvas, and
// then never runs a frame — an absent property fails as far from its cause as a
// wrong one does.
//
// The subscriber number is the one the WIPI platforms answer with, since the
// question is about the handset rather than about which runtime is asking. The
// vendor deliberately names no real manufacturer, for the reason the MIDP names
// above do not.
var systemProperties = map[string]string{
	"microedition.platform":      "wfeature",
	"microedition.profiles":      "MIDP-1.0",
	"microedition.configuration": "CLDC-1.0",
	"microedition.encoding":      "ISO-8859-1",
	"microedition.locale":        "ko-KR",

	"m.VENDER": "wfeature",
	// The model number is read as a number — one title parses it before it
	// compares it against the two handsets it carries workarounds for — so it
	// is a number this runtime can answer without claiming to be either.
	"m.MODEL": "0",
	// The same number under the name one title reads it by. A title asking a
	// handset for a name the handset does not have would have got null there
	// too, so this is the archive's own spelling rather than a second fact,
	// and answering it costs nothing: the value is the one m.MODEL answers and
	// it matches none of the models any title carries a workaround for.
	"m.MONDEL": "0",
	// m.CARRIER is not in this table: it is derived from the subscriber
	// number, because the two are one fact about one line. See
	// subscriberCarrier.
	"m.COLOR": "7",
	"m.SK_VM": "10",
	// Two more handset facts, both read the way the vendor string above is:
	// straight into String.equals or String.length with no null check between.
	// A static sweep of the ninety local archives for that shape — a
	// getProperty whose answer is dereferenced before anything tests it —
	// names m.EXT_SW in two titles and m.TYPE in six, and the two that stop
	// today stop exactly there, one inside its MIDlet constructor and one
	// inside the method that reads the handset. The values are chosen to match
	// none of the constants a title compares against: not the firmware
	// revision one looks for, and neither of the two network types another
	// switches on.
	"m.EXT_SW":             "0",
	"m.TYPE":               "0",
	"com.xce.wipi.version": "",
}

// subscriberCarrier is the network code for a subscriber number.
//
// **`m.CARRIER` and `MIN` are one fact, and answering them separately made
// them disagree.** Titles of this era do not read the carrier to learn who the
// network is; they read it to put back the digits `MIN` does not carry. The
// routine is always the same one: take `MIN`, drop the leading network digits
// from it, and prepend the prefix the carrier code names — `SKT` is 011, `STI`
// 017, `KTF` 016, `HSP` 018, `LGT` 019, and the unified `010` is its own code
// because after the numbering change a line's prefix no longer says who its
// network is. Sixty-six classes across the local corpus read `m.CARRIER`;
// sixty-four of them carry that whole table, one carries part of it, and the
// last reads the property and discards the answer on the next instruction. So
// there is no second reader to weigh this against.
//
// A constant `SKT` beside a subscriber number of any other shape therefore
// answers a *different line* than `MIN` does: with the default number, a title
// asking this runtime what handset it is on is told 011-0000-0000 by one call
// and 010-0000-0000 by the other. That is not a preference, it is two answers
// to one question, and it is why deriving the code from the number is the
// correction rather than picking a better constant.
//
// It matters because of what the reconstructed number is *for*: several local
// titles hash it, together with a slice of their own service id and a
// per-title constant, and compare the digest against a key in their
// descriptor. Nothing recovers the number that key was issued to — see
// `docs/history/skt.md`, "Five titles check their licence against the handset's
// number" — but a user who knows it can set it (`-number`, WFEATURE_PHONE_NUMBER),
// and with a constant carrier code that lever only ever worked for a number
// beginning 011. Every other number was rebuilt into a number the user does
// not have.
//
// An unrecognised prefix answers `SKT`, which is the platform this is and the
// value that was answered before there was a rule.
func subscriberCarrier(number string) string {
	if len(number) >= 3 {
		switch number[:3] {
		case "010":
			return "010"
		case "011":
			return "SKT"
		case "016":
			return "KTF"
		case "017":
			return "STI"
		case "018":
			return "HSP"
		case "019":
			return "LGT"
		}
	}
	return "SKT"
}

// getSystemProperty answers the MIDP system properties. The specification says
// an unknown name is null rather than an error, and a title that probes for an
// optional capability depends on that: refusing would turn "this host does not
// have it" into a crash.
func (runtime *Runtime) getSystemProperty(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	key, err := javaString(arguments, 0)
	if err != nil {
		return jvm.VoidValue(), fmt.Errorf("system property key: %w", err)
	}
	// Snapshot after Host setup and retain one identity throughout this run,
	// including its carrier prefix and authentication checks.
	value, ok := systemProperties[key]
	if key == "MIN" || key == "m.MIN" {
		value, ok = runtime.subscriberNumber, true
	}
	// The carrier describes the same snapshot; see subscriberCarrier.
	if key == "m.CARRIER" {
		value, ok = subscriberCarrier(runtime.subscriberNumber), true
	}
	if !ok {
		return jvm.ReferenceValue(nil), nil
	}
	return jvm.ReferenceValue(&jvm.Object{ClassName: "java/lang/String", Native: value}), nil
}

func (runtime *Runtime) notifyPaused(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	if err := validateMIDletReceiver(arguments); err != nil {
		return jvm.VoidValue(), err
	}
	err := runtime.events.Post("MIDlet.notifyPaused", func() error {
		if runtime.State() == StateActive {
			runtime.transition("notifyPaused", StatePaused)
		}
		return nil
	})
	return jvm.VoidValue(), runtime.queueNotificationError("notifyPaused", err)
}

func (runtime *Runtime) notifyDestroyed(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	if err := validateMIDletReceiver(arguments); err != nil {
		return jvm.VoidValue(), err
	}
	err := runtime.events.Post("MIDlet.notifyDestroyed", func() error {
		state := runtime.State()
		if state != StateDestroyed && state != StateError {
			runtime.transition("notifyDestroyed", StateDestroyed)
		}
		return nil
	})
	return jvm.VoidValue(), runtime.queueNotificationError("notifyDestroyed", err)
}

// exit is System.exit reaching the lifecycle. It is deliberately the same post
// notifyDestroyed makes rather than an immediate teardown: the call is made
// from guest code that is still running, and ending the runtime under it would
// take the thread out mid-frame.
func (runtime *Runtime) exit(status int32) error {
	if runtime.logger != nil {
		runtime.logger.Debug("MIDlet called System.exit", "status", status)
	}
	err := runtime.events.Post("System.exit", func() error {
		state := runtime.State()
		if state != StateDestroyed && state != StateError {
			runtime.transition("exit", StateDestroyed)
		}
		return nil
	})
	return runtime.queueNotificationError("exit", err)
}

func (runtime *Runtime) resumeRequest(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	if err := validateMIDletReceiver(arguments); err != nil {
		return jvm.VoidValue(), err
	}
	err := runtime.events.Post("MIDlet.resumeRequest", func() error {
		if runtime.State() != StatePaused {
			return nil
		}
		return runtime.resume(true)
	})
	return jvm.VoidValue(), runtime.queueNotificationError("resumeRequest", err)
}

func (runtime *Runtime) queueNotificationError(name string, err error) error {
	if err == nil {
		return nil
	}
	return runtime.fail("queue "+name, err)
}

func (runtime *Runtime) invalidState(action string, state LifecycleState) error {
	return fmt.Errorf("%w: cannot %s MIDlet in %s state", ErrInvalidLifecycleState, action, state)
}

func (runtime *Runtime) transition(event string, next LifecycleState) {
	runtime.stateMu.Lock()
	previous := runtime.state
	runtime.state = next
	runtime.stateMu.Unlock()
	if runtime.logger != nil {
		runtime.logger.Debug("MIDlet lifecycle transition", "event", event, "from", previous, "to", next)
	}
	if next == StateDestroyed || next == StateError {
		runtime.endAudioWaits()
		runtime.VM.Close()
		runtime.storeAtSessionEnd()
	}
}

func (runtime *Runtime) fail(action string, cause error) error {
	failure := runtime.lifecycleFailure(action, cause)
	runtime.recordFailure(action, cause, failure, StateError)
	return failure
}

func (runtime *Runtime) lifecycleFailure(action string, cause error) error {
	return fmt.Errorf("%s MIDlet %s: %w", action, runtime.Archive.Descriptor.MainClass, cause)
}

func (runtime *Runtime) recordFailure(action string, cause, failure error, next LifecycleState) {
	runtime.stateMu.Lock()
	previous := runtime.state
	runtime.state = next
	runtime.lastError = failure
	runtime.stateMu.Unlock()
	if next == StateDestroyed || next == StateError {
		runtime.endAudioWaits()
		runtime.VM.Close()
		runtime.storeAtSessionEnd()
	}
	if runtime.logger != nil {
		runtime.logger.Error("MIDlet lifecycle failed", "action", action, "from", previous, "to", next, "error", cause)
	}
}

func (runtime *Runtime) isRecordedFailure(err error) bool {
	runtime.stateMu.RLock()
	defer runtime.stateMu.RUnlock()
	return runtime.lastError != nil && errors.Is(err, runtime.lastError)
}

func validateMIDletReceiver(arguments []jvm.Value) error {
	receiver, err := referenceArgument(arguments, 0)
	if err != nil {
		return err
	}
	if receiver == nil {
		return fmt.Errorf("MIDlet receiver is null")
	}
	return nil
}

func javaString(arguments []jvm.Value, index int) (string, error) {
	object, err := referenceArgument(arguments, index)
	if err != nil {
		return "", err
	}
	if object == nil {
		return "", fmt.Errorf("argument %d is null", index)
	}
	value, ok := object.Native.(string)
	if object.ClassName != "java/lang/String" || !ok {
		return "", fmt.Errorf("argument %d is not a string", index)
	}
	return value, nil
}

func referenceArgument(arguments []jvm.Value, index int) (*jvm.Object, error) {
	if index < 0 || index >= len(arguments) {
		return nil, fmt.Errorf("argument %d is missing", index)
	}
	object, err := arguments[index].Reference()
	if err != nil {
		return nil, fmt.Errorf("argument %d: %w", index, err)
	}
	return object, nil
}

func newGuestException(className, message string) error {
	return &jvm.GuestException{
		Object:  &jvm.Object{ClassName: className, Native: message},
		Message: message,
	}
}

func objectClass(object *jvm.Object) string {
	if object == nil {
		return ""
	}
	return object.ClassName
}
