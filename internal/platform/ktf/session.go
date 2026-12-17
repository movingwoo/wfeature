package ktf

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/movingwoo/wfeature/internal/armcore"
	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/cheat"
	"github.com/movingwoo/wfeature/internal/jvm"
	"github.com/movingwoo/wfeature/internal/platform/compatibility"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
	"github.com/movingwoo/wfeature/internal/wipic"
)

// ErrGuestExited reports that guest code called MC_knlExit: the game ended on
// its own terms and the Host should close the session, not report a failure.
var ErrGuestExited = errors.New("KTF guest requested exit")

// Session drives one KTF game from archive bytes to a running lifecycle. It
// composes the load, initialization, and startApp sequence every Host shares,
// then exposes the cooperative service loop as single ticks.
type Session struct {
	Archive         *Archive
	Client          *Client
	options         SessionOptions
	cheat           *cheat.Session
	cheatConsole    *cheat.Console
	archiveIdentity [32]byte
}

// Vibration reports what the guest has asked the handset's motor to do. The
// Host decides what to do about it; this runtime only records the request. A
// title that has never asked reports a zero request, which a Host reads as
// nothing to do.
func (session *Session) Vibration() backend.Vibration {
	if session == nil || session.Client == nil {
		return backend.Vibration{}
	}
	return session.Client.Vibrator.State()
}

// SessionOptions bound guest execution for one session.
type SessionOptions struct {
	// DisableAuthentication opts out of automatic compatibility for diagnostics.
	DisableAuthentication bool
	// MaxSteps caps the ARM instructions of each bounded guest run. Zero
	// selects the startApp acceptance ceiling real games require.
	MaxSteps uint64
	// TimerLimit caps timer callbacks per tick. Zero selects a default.
	TimerLimit int
	// ThreadSliceSteps caps the ARM steps one guest thread runs per tick
	// before parking. Zero selects a default.
	ThreadSliceSteps uint64
	// ServiceSteps caps the total ARM steps one Host service call — a timer
	// round, a key delivery, a paint — may spend before it fails with
	// ErrServiceStepLimit. It is a ceiling on a call that never returns, not
	// on one that takes a while: MaxSteps still bounds each window, and
	// exhausting a window only renews it. Zero selects a default that covers
	// the longest save load these games perform.
	ServiceSteps uint64
	// ServiceWait caps how long one Host service call may spend waiting on the
	// session clock before it fails with ErrServiceWaitLimit. A guest that
	// waits by polling the clock inside a delay loop — which is how a title
	// paces its opening sequence with no scheduler to yield to — spends steps
	// without doing work, so those windows are charged here instead of against
	// ServiceSteps. Zero selects a default.
	ServiceWait time.Duration
	// SaveStore persists guest saves. When nil and SaveRoot is set, a
	// directory store scoped by the archive PID is attached instead.
	SaveStore wipicrt.SaveStore
	// SaveRoot is the directory Hosts with filesystem access use for saves;
	// each game persists under <SaveRoot>/<PID>. See SaveOwner for why the
	// PID and not the AID.
	SaveRoot string
	// Clock is the time source the waits a game asks for are measured
	// against. Nil selects the wall clock, which is what an interactive Host
	// wants: the game then runs at the speed it was written for. A Host that
	// runs ticks in a batch passes a ManualClock and drives it with
	// SkipToNextDeadline so the waits cost no real time.
	Clock wipicrt.Clock
	// Speed scales the game's pace. Zero and 1 both select the original
	// speed; see Client.SetSpeed for the range.
	Speed float64
	// TraceLimit is how many recent runtime boundary events Session.Diagnostics
	// reports in order. Zero keeps only the counted totals. Hosts enable this
	// in debug builds; release builds leave it at zero.
	TraceLimit int
	// Logger receives session lifecycle events at debug level. Nil is silent.
	Logger *slog.Logger
	// AudioSink is where sound the game plays goes. Nil is silent, which is
	// what a Host without an audio device wants; the game still runs its
	// playback calls and still gets the answers it expects.
	AudioSink backend.AudioSink
	FrameSink backend.FrameSink
	// Width and Height name the handset the game is told it runs on. Anything
	// but two positive sides names none, and the title starts on the handset
	// its descriptor declares, or on the platform's own 240x320 where the
	// descriptor cannot say; see PackagedScreen. It is what the guest is told
	// rather than how large the Host draws the result; see Client.SetScreen.
	Width, Height int
	// Debug is handed the ARM core once it exists and before any guest code
	// has run. It is for the local investigation probes, and what it is for is
	// the horizon: a debugger attached to a finished session cannot see the
	// client's own initialization or `startApp`, which is exactly where a
	// title that never reaches a session fails. Breakpoints and watches armed
	// here do see them. No Host sets it.
	Debug func(*armcore.Core)
}

const (
	// The ceiling is what a real game's startApp needs, and two local titles
	// spend between fifty and a hundred million instructions in one native
	// call there — decompressing what they load before they draw anything.
	// Both finish in under a second of Host time, so the old fifty million
	// was not protecting against a runaway; it was cutting off a loader.
	sessionDefaultMaxSteps = 100_000_000
	// startupSliceSteps bounds guest execution between PendingSession pumps.
	startupSliceSteps = 8_000_000
)

var errStartCancelled = fmt.Errorf("KTF session start was cancelled")

// PendingSession is a session start running on a background goroutine. The
// startup guest execution parks after every slice of steps; each Pump grants
// the next slice, so a browser Host can keep its event loop alive during the
// tens of seconds a real game's startApp takes.
type PendingSession struct {
	grants  chan struct{}
	done    chan struct{}
	stopped bool
	session *Session
	err     error
}

// StartSessionAsync begins StartSession in the background. The returned
// PendingSession must be pumped until it reports completion.
func StartSessionAsync(ctx context.Context, data []byte, options SessionOptions) *PendingSession {
	pending := &PendingSession{grants: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(pending.done)
		// A start runs the archive's own initialization and its startApp, so
		// this goroutine is guest code and a panic here would be an unsupported
		// archive taking the process down instead of reporting itself. It is
		// the start's error either way; see backend.GuestPanic.
		defer func() {
			if recovered := recover(); recovered != nil {
				pending.session = nil
				pending.err = backend.GuestPanic(options.Logger, "KTF session start", recovered)
			}
		}()
		pending.session, pending.err = startSession(ctx, data, options, func(context.Context) error {
			if _, ok := <-pending.grants; !ok {
				return errStartCancelled
			}
			return nil
		})
	}()
	return pending
}

// Pump grants one startup slice and reports whether the start finished. When
// finished it returns the start error, if any; Session then holds the result.
func (pending *PendingSession) Pump() (bool, error) {
	if pending == nil {
		return true, fmt.Errorf("KTF pending session is nil")
	}
	if pending.stopped {
		return true, errStartCancelled
	}
	select {
	case <-pending.done:
		return true, pending.err
	case pending.grants <- struct{}{}:
		select {
		case <-pending.done:
			return true, pending.err
		default:
			return false, nil
		}
	}
}

// Session returns the started session once Pump reported completion without
// an error.
func (pending *PendingSession) Session() *Session {
	if pending == nil {
		return nil
	}
	return pending.session
}

// Close cancels a start that has not finished; the background goroutine fails
// its next park and exits.
func (pending *PendingSession) Close() {
	if pending == nil || pending.stopped {
		return
	}
	pending.stopped = true
	close(pending.grants)
}

// StartSession opens a KTF archive, executes the client's entry and
// initialization functions, constructs the ADF main class, and calls
// startApp with an empty argument array like the original launcher.
func StartSession(ctx context.Context, data []byte, options SessionOptions) (*Session, error) {
	return startSession(ctx, data, options, nil)
}

// StartFailure is what a start reports once guest code has run. The interesting
// half of a start that fails is what the game was doing when it stopped, and
// until this existed that half was thrown away: there is no session to ask, so
// `-diag` wrote nothing for exactly the archives whose failure is hardest to
// read. The error is unchanged — every caller that only tests it sees what it
// always saw — and a Host that wants the trace unwraps this.
type StartFailure struct {
	// Err is the failure itself.
	Err error
	// Diagnostics is the boundary trace of the run that failed. It is empty
	// when the failure came before the runtime existed, and when the Host did
	// not ask for tracing.
	Diagnostics wipicrt.Diagnostics
}

func (failure *StartFailure) Error() string {
	if failure == nil || failure.Err == nil {
		return "KTF session start failed"
	}
	return failure.Err.Error()
}

func (failure *StartFailure) Unwrap() error {
	if failure == nil {
		return nil
	}
	return failure.Err
}

// StartDiagnostics reports the boundary trace carried by a failed start, if the
// error is one. A caller that has only an error uses this rather than reaching
// for the type.
func StartDiagnostics(err error) (wipicrt.Diagnostics, bool) {
	var failure *StartFailure
	if errors.As(err, &failure) && failure != nil {
		return failure.Diagnostics, true
	}
	return wipicrt.Diagnostics{}, false
}

func startSession(ctx context.Context, data []byte, options SessionOptions, startupHook func(context.Context) error) (*Session, error) {
	session, err := loadSession(data, options)
	if err != nil {
		return nil, err
	}
	if err := session.start(ctx, startupHook); err != nil {
		return nil, err
	}
	return session, nil
}

func loadSession(data []byte, options SessionOptions) (*Session, error) {
	archive, err := Open(data)
	if err != nil {
		return nil, err
	}
	client, err := newSessionClient(archive, options, saveKeyNumber(options))
	if err != nil {
		return nil, err
	}
	return &Session{Archive: archive, Client: client, options: options, archiveIdentity: backend.SaveIdentity(data)}, nil
}

// start enters the guest on the loaded client, including the launcher's
// handset and storage setup before the main class is constructed.
func (session *Session) start(ctx context.Context, startupHook func(context.Context) error) error {
	archive, client, options := session.Archive, session.Client, session.options
	client.Log("KTF session loading",
		"aid", archive.Descriptor.AID,
		"main_class", archive.Descriptor.MainClass,
		"client", archive.JAR.Client.Name,
		"max_steps", client.Core().MaxSteps())
	// Said here rather than where the client is built, because a restore
	// builds one the same way and then puts back the screen its record was
	// taken on: a line naming the descriptor's screen there would describe a
	// screen the restored title is not running on.
	if width, height, declared := sessionScreen(archive.Descriptor, options); declared {
		client.Log("KTF screen taken from the descriptor", "width", width, "height", height)
	}
	if startupHook != nil {
		// Startup guest runs park every slice so a Host event loop stays
		// responsive during the long DRM/initialization phase; the hook and
		// budget come off before the session's normal service loop begins.
		client.Thread.SetStepBudget(startupSliceSteps)
		client.Thread.SetLimitHook(startupHook)
		defer func() {
			client.Thread.SetStepBudget(0)
			client.Thread.SetLimitHook(nil)
		}()
	}
	if !options.DisableAuthentication {
		client.authentication = backend.AuthenticationUnsupported
		if certificate, ok := authenticationCertificate(archive, client.SubscriberNumber); ok {
			if err := client.selectCertificate(certificate, backend.AuthenticationKTFCertificate23); err != nil {
				return err
			}
		}
	}
	// Everything from here on has run guest code, so a failure carries the
	// trace of what the game was doing when it stopped.
	failed := func(err error) error {
		return &StartFailure{Err: err, Diagnostics: session.Diagnostics()}
	}
	// The two generations reach the same runtime by different routes. An
	// older module is handed the platform's callback table and publishes its
	// classes for this side to link; the current one relocates itself, hands
	// back an executable descriptor and registers its own. Everything after
	// this point is shared. See module_link.go.
	if client.IsModule() {
		entrySummary, err := client.ExecuteModuleEntry(ctx)
		if err != nil {
			client.Log("KTF module entry failed", "error", err)
			return failed(err)
		}
		client.Log("KTF module started", "steps", entrySummary.Steps)
	} else {
		entrySummary, err := client.ExecuteEntry(ctx, nil)
		if err != nil {
			client.Log("KTF entry failed", "error", err)
			return failed(err)
		}
		client.Log("KTF entry executed", "steps", entrySummary.Steps)
		if _, err := client.Initialize(ctx, entrySummary.Context.Registers[0]); err != nil {
			client.Log("KTF initialization failed", "error", err)
			return failed(err)
		}
		client.Log("KTF initialized")
	}
	// The 52-byte reader obtains its cipher through the relocated pointer
	// table. Inspect it before constructing the application, after the loader
	// has established those pointers. The certificate and subscriber adapters
	// patch no guest instruction or table; the archived-subscriber sites below
	// do, each after its code has been checked.
	if !options.DisableAuthentication {
		files := archive.GuestFiles()
		if client.authentication == backend.AuthenticationUnsupported && (len(files[certificateName]) == 52 || len(files["prefs"]) == 64) {
			if image, err := client.ImageBytes(); err == nil {
				if certificate, ok := authenticationCertificate52(archive, image, client.SubscriberNumber); ok {
					if err := client.selectCertificate(certificate, backend.AuthenticationKTFCertificate52); err != nil {
						return failed(err)
					}
				} else if number, ok := authenticationSubscriber(archive, image); ok {
					client.SubscriberNumber = number
					client.AttachSaveStore(authenticationSubscriberReceipt(client.SaveStore, archive, client.revision.Digest(), number))
					client.authentication = backend.AuthenticationKTFSubscriber
				}
			}
		}
		// A registered client compares a record its capture carries with the
		// handset. The client has relocated itself by now, so the comparison
		// is where it will execute.
		if client.authentication == backend.AuthenticationUnsupported {
			configured := wipic.ConfiguredSubscriberNumber() != ""
			switch {
			case client.revision.Has(compatibility.KTFSaveSubscriberIdentity):
				status, err := applySaveSubscriberIdentity(client.Core().Memory(), client.revision.Digest(), configured)
				if err != nil {
					return failed(err)
				}
				client.authentication = status
			case client.revision.Has(compatibility.KTFSaveOwnerHandset):
				if err := client.selectSaveOwnerHandset(configured); err != nil {
					return failed(err)
				}
			}
		}
		// A registered client's saves are keyed by the handset; the session
		// presented the capture's under its own key when it was built.
		if client.authentication == backend.AuthenticationUnsupported && client.revision.Has(compatibility.KTFSaveSubscriberKey) {
			client.authentication = backend.AuthenticationKTFSaveSubscriber
			if wipic.ConfiguredSubscriberNumber() != "" {
				client.authentication = backend.AuthenticationGuestManaged
			}
		}
		client.Log("authentication compatibility", "status", client.authentication)
	}
	// A registered client answers a save it does not accept by writing its
	// defaults, and that routine goes through a null pointer.
	if client.revision.Has(compatibility.KTFNullPageMemory) {
		if err := mapNullPage(client.Core().Memory()); err != nil {
			return failed(err)
		}
	}
	// A registered client's dial callback drops the failure every dial gets
	// here, and the title waits on it without end.
	if client.revision.Has(compatibility.KTFDialFailureNotice) {
		if err := applyDialFailureNotice(client.Core().Memory(), client.revision.Digest()); err != nil {
			return failed(err)
		}
	}
	// A registered client deletes a save whose recorded file time is not the
	// file's time now, which no save a capture carries can match here.
	if client.revision.Has(compatibility.KTFSaveFileTime) {
		if err := applySaveFileTime(client.Core().Memory(), client.revision.Digest()); err != nil {
			return failed(err)
		}
	}
	// The main class's constructor and startApp are the first Host service
	// call, and they get the allowance every later one does. Two local titles
	// decompress their resources inside one native call of startApp, between
	// 150 and 300 million instructions, past the single window a bounded run
	// gets; the ceiling alone called them broken. A start that pumps its own
	// slices keeps its hook, which already renews every window.
	if startupHook == nil {
		defer client.BeginHostService(ctx)()
	}
	object, _, err := client.NewObject(ctx, archive.Descriptor.MainClass, "()V")
	if err != nil {
		client.Log("KTF main class construction failed", "class", archive.Descriptor.MainClass, "error", err)
		return failed(fmt.Errorf("construct KTF main class %s: %w", archive.Descriptor.MainClass, err))
	}
	arguments, err := client.newStringArrayObject()
	if err != nil {
		return failed(err)
	}
	if _, err := client.InvokeVirtual(ctx, object, "startApp", "([Ljava/lang/String;)V", jvm.ReferenceValue(arguments)); err != nil {
		client.Log("KTF startApp failed", "class", archive.Descriptor.MainClass, "error", err)
		return failed(fmt.Errorf("start KTF main class %s: %w", archive.Descriptor.MainClass, err))
	}
	client.Log("KTF startApp returned", "class", archive.Descriptor.MainClass)
	return nil
}

// newStringArrayObject allocates the empty [Ljava/lang/String; guest array
// startApp receives from the original launcher.
func (client *Client) newStringArrayObject() (*jvm.Object, error) {
	classAddress, err := client.runtime.ensureJavaClass("[Ljava/lang/String;")
	if err != nil {
		return nil, err
	}
	metadata, ok := client.JVM().AOTClassAt(classAddress)
	if !ok {
		return nil, fmt.Errorf("[Ljava/lang/String; is not registered")
	}
	address, err := client.runtime.allocateAOTArrayObject(metadata, 0)
	if err != nil {
		return nil, err
	}
	object, ok := client.JVM().AOTObject(address)
	if !ok {
		return nil, fmt.Errorf("startApp arguments array is not bound")
	}
	return object, nil
}

// Tick performs one cooperative service round: pending WIPI C timers, one
// queued guest thread — plus any workers that finish, which is not what the
// limit shares out — and a card paint. It reports whether any service ran, so
// Hosts can idle when the game is fully waiting.
func (session *Session) Tick(ctx context.Context) (bool, error) {
	if session == nil || session.Client == nil {
		return false, fmt.Errorf("KTF session is not started")
	}
	timerLimit := session.options.TimerLimit
	if timerLimit <= 0 {
		timerLimit = wipicrt.SessionDefaultTimerLimit
	}
	client := session.Client
	client.Costs.Rounds++
	modal := client.modalOpen.Load()
	var ranTimers int
	var timerErr error
	phase := client.PhaseClock()
	if modal {
		ranTimers, timerErr = client.ServiceTimerTasks(ctx, timerLimit)
	} else {
		ranTimers, timerErr = client.ServiceTimers(ctx, timerLimit)
	}
	client.SincePhase(phase, &client.Costs.Timers)
	if timerErr = client.absorbUncaughtCallback("timer", timerErr); timerErr != nil {
		client.Log("KTF timer service failed", "error", timerErr)
		return ranTimers > 0, timerErr
	}

	phase = client.PhaseClock()
	ranThreads, threadErr := client.ServiceThreads(ctx, 1)
	client.SincePhase(phase, &client.Costs.Threads)
	if threadErr = client.absorbUncaughtCallback("thread", threadErr); threadErr != nil {
		client.Log("KTF thread service failed", "error", threadErr)
		return ranTimers+ranThreads > 0, threadErr
	}

	if modal {
		// Private worker stacks can advance while doModal owns the client
		// thread. Its own callbacks wait for paint to return.
		client.Run.Lock()
		defer client.Run.Unlock()
		_, painted, err := client.serviceModalPaint(ctx)
		return ranTimers+ranThreads > 0 || painted, client.absorbUncaughtCallback("paint", err)
	}

	phase = client.PhaseClock()
	ranEvents, eventErr := client.ServiceEvents(ctx)
	client.SincePhase(phase, &client.Costs.Events)
	if eventErr = client.absorbUncaughtCallback("event", eventErr); eventErr != nil {
		client.Log("KTF event service failed", "error", eventErr)
		return ranTimers+ranThreads+ranEvents > 0, eventErr
	}

	// Skipping a paint is a trade — the picture for the logic in the same round
	// — and a round with no logic in it has nothing to trade. Not all games put
	// their frame loop in a timer or a thread: one runs it from its card's
	// paint, so a skip there drops the only work the round had. And because the
	// client thread advances its own next wake-up inside that paint, skipping
	// left it perpetually due, which the Host reads as work waiting and spins
	// on. The screen kept updating, at a cost of a busy core and a million
	// empty rounds a minute.
	if ranTimers+ranThreads+ranEvents == 0 {
		client.skipPaint = false
	}
	painted := false
	if !client.skipPaint {
		phase = client.PhaseClock()
		// This one phase is timed whether or not a report asked for phase
		// timing, because what a paint costs is half of the decision to drop
		// one and a decision that only worked while someone was taking a
		// report would be the wrong decision every time a person was actually
		// playing. It is two clock reads against the nineteen a round the
		// guest already spends asking the time. The wall is the right clock
		// here even when the session is on another: the question is what the
		// host spends, not what the guest is told.
		paintStarted := time.Now()
		var paintErr error
		painted, paintErr = client.ServicePaint(ctx)
		client.notePaintCost(time.Since(paintStarted))
		client.SincePhase(phase, &client.Costs.Paint)
		if paintErr = client.absorbUncaughtCallback("paint", paintErr); paintErr != nil {
			client.Log("KTF paint failed", "error", paintErr)
			return true, paintErr
		}
	}

	phase = client.PhaseClock()
	cheatErr := session.serviceCheat()
	client.SincePhase(phase, &client.Costs.Cheat)
	if cheatErr != nil {
		return true, cheatErr
	}

	phase = client.PhaseClock()
	audioErr := client.ServiceAudio()
	client.SincePhase(phase, &client.Costs.Audio)
	if audioErr != nil {
		return true, audioErr
	}

	phase = client.PhaseClock()
	collectErr := session.collectGuestObjects()
	client.SincePhase(phase, &client.Costs.Collect)
	if collectErr != nil {
		return true, collectErr
	}
	if err := session.deliverModalLifecycle(ctx); err != nil {
		return true, err
	}
	return ranTimers > 0 || ranThreads > 0 || ranEvents > 0 || painted, nil
}

// The first full round after doModal returns services the work the guest
// posted from its paint. Visibility changes that arrived later can then enter
// the client thread at their normal boundary, in order.
func (session *Session) deliverModalLifecycle(ctx context.Context) error {
	client := session.Client
	client.Run.Lock()
	if client.modalOpen.Load() || len(client.modalLifecycle) == 0 {
		client.Run.Unlock()
		return nil
	}
	queue := client.modalLifecycle
	client.modalLifecycle = nil
	client.Run.Unlock()
	for _, name := range queue {
		if err := client.lifecycleResult(client.invokeJletLifecycle(ctx, name, "()V"), name); err != nil {
			return err
		}
	}
	return nil
}

// TickFor runs service rounds until the guest has nothing due, a frame is
// ready, or the budget is spent. It reports whether anything progressed and
// how long the Host should wait before coming back.
//
// A Host that can only re-enter on a timer needs this. One round services a
// single thread slice, and a game asks for thousands of those a second, so a
// Host clocked at sixty entries a second delivers a fraction of the execution
// the guest asked for and the game runs slow rather than badly. Doing the
// rounds here instead means one entry covers as many as the guest has due.
//
// The budget is what keeps that from becoming the opposite problem. On a page
// this runs on the thread that also has to draw, so a round that overruns is
// a dropped frame; the budget bounds one entry's share of it. A round already
// running when the budget goes is not cut short, because guest code cannot be
// suspended mid-call, so the overrun is one round rather than none.
func (session *Session) TickFor(ctx context.Context, budget time.Duration) (bool, time.Duration, error) {
	return session.TickForInput(ctx, budget, nil)
}

// TickForInput returns between complete rounds when input is waiting.
// A short batch initiated by input does not signal paint saturation.
func (session *Session) TickForInput(ctx context.Context, budget time.Duration, pending func() bool) (bool, time.Duration, error) {
	if session == nil || session.Client == nil {
		return false, 0, fmt.Errorf("KTF session is not started")
	}
	progressed := false
	client := session.Client
	entered := client.Now()
	deadline := entered.Add(budget)
	for {
		client.skipPaint = session.behindOnPaint()
		ran, err := session.Tick(ctx)
		if client.skipPaint {
			client.PaintsDrop++
		} else {
			client.lastPaint = client.Now()
		}
		client.skipPaint = false
		progressed = progressed || ran
		if err != nil {
			return progressed, 0, err
		}
		if pending != nil && pending() {
			return progressed, 0, nil
		}
		// Nothing is due until the guest's own next deadline, so the Host can
		// sleep exactly that long instead of polling until it arrives.
		if wait, parked := session.waitBeforeNextRound(); parked {
			client.noteEntryLoad(client.Now().Sub(entered), wait)
			return progressed, wait, nil
		}
		if !client.Now().Before(deadline) {
			// The entry stopped on its budget with work still due, which is
			// saturation by definition: there was no wait to spend.
			client.noteEntryLoad(client.Now().Sub(entered), budget)
			return progressed, 0, nil
		}
	}
}

// Painting is what a slow host has to give up first.
//
// A round is a card paint and the game logic that led to it, and the paint is
// almost all of it — measured at 96% against 3% for the guest threads. A host
// that can afford three rounds a second is therefore not running the game at
// three frames a second; it is running the game's *logic* at three ticks a
// second, which is a game in slow motion rather than a game with a low frame
// rate. Everything the guest paces off its own clock — animation, timers,
// enemy movement — drifts against a wall clock that keeps going.
//
// Dropping the paint gives that back. The logic keeps its rounds at 4% of the
// cost, and the screen updates as often as the host can manage. A game at ten
// frames a second running at the right speed is playable; the same game at
// three frames a second running at a fifth of its speed is not.
// The signal has to be saturation, not lateness.
//
// The obvious test — "is this round starting after the deadline it was due" —
// fires on a host that is keeping up perfectly well, because a round that
// finishes a frame's work naturally lands past the deadline that scheduled it.
// Measured, that dropped a desktop from 104 frames a second to 9 while gaining
// nothing, which is the opposite of the point.
//
// What actually distinguishes a host in trouble is that an entry costs more
// than the wait the guest asked for afterwards. A desktop spends 16ms and is
// then asked to wait 32ms: it has half its time spare and must never skip. A
// phone spends 282ms against the same 32ms wait: it is nine times oversubscribed
// and every paint it drops buys back a round of logic. Both numbers are already
// on hand at the end of an entry, and averaging them over recent entries keeps
// one slow frame from triggering the behaviour.
const (
	// paintSaturationBias is how much of its schedule a host must be using
	// before it gives up paints. Slightly over one keeps a host that is merely
	// close to its budget from oscillating.
	paintSaturationBias = 1.1
	// maxPaintInterval is the longest the screen may go without an update, no
	// matter how far behind the host is. Without a floor a host that never
	// catches up would stop painting altogether.
	maxPaintInterval = 100 * time.Millisecond
	// paintLoadSmoothing weights the newest entry against the running average.
	paintLoadSmoothing = 0.25
	// paintShareFloor is how much of an entry the paint must be before
	// dropping it is worth the frame.
	//
	// Saturation alone was not enough to ask. Dropping a paint gives back what
	// the paint costs, and a title that draws from its card paint hands back
	// nearly the whole round — 96% against 3% for its threads, which is the
	// measurement this behaviour was built on. But not every title draws
	// there. One measured here spends its rounds in a timer, drawing into its
	// own buffer, and its card paint reads four clip values and flushes: 48µs
	// against a 35ms round. Its rounds ran long for reasons the paint had no
	// part in, so every drop bought back 0.1% of a round and cost a frame, and
	// because the load never fell the next round dropped too. Half the frames
	// of an eight-second stretch went that way and the game got no faster for
	// any of them.
	//
	// A quarter sits four orders of magnitude from that title and three from
	// the one the behaviour was built for, so it is a floor on "could this
	// possibly help" rather than a tuned number, and it is meant to stay one.
	paintShareFloor = 0.25
)

// noteEntryLoad records what one entry cost against the wait the guest asked
// for afterwards, which is the ratio behindOnPaint reads.
func (client *Client) noteEntryLoad(cost, wait time.Duration) {
	if wait <= 0 {
		// The guest had work due immediately, so this entry says nothing about
		// how much slack the host has.
		return
	}
	load := cost.Seconds() / wait.Seconds()
	if client.PaintLoad == 0 {
		client.PaintLoad, client.EntryCost = load, cost
		return
	}
	client.PaintLoad += paintLoadSmoothing * (load - client.PaintLoad)
	client.EntryCost += time.Duration(paintLoadSmoothing * float64(cost-client.EntryCost))
}

// notePaintCost records what one card paint ran to. Only a paint that actually
// happened arrives here, which is what keeps the average steady across a
// stretch of dropped ones — an average that fell while paints were being
// dropped would stop the dropping, restore it, and oscillate.
func (client *Client) notePaintCost(cost time.Duration) {
	if client.PaintCost == 0 {
		client.PaintCost = cost
		return
	}
	client.PaintCost += time.Duration(paintLoadSmoothing * float64(cost-client.PaintCost))
}

// behindOnPaint answers whether this round should skip its paint: the host is
// using more time than the guest's own schedule leaves it, and the screen has
// been updated recently enough that skipping one more will not read as a
// freeze.
func (session *Session) behindOnPaint() bool {
	client := session.Client
	if client.PaintLoad < paintSaturationBias {
		return false
	}
	// The host is over its schedule; this asks whether the paint is what it is
	// over on. An entry can hold more than one round, which understates the
	// paint's share — but a saturated entry is the case that matters and that
	// one is a single round which overran the budget, so the two agree exactly
	// where the answer counts.
	if client.EntryCost > 0 &&
		client.PaintCost.Seconds() < paintShareFloor*client.EntryCost.Seconds() {
		return false
	}
	now := client.Now()
	return !client.lastPaint.IsZero() && now.Sub(client.lastPaint) < maxPaintInterval
}

// waitBeforeNextRound answers how long until the guest has work due, and
// whether it is parked at all. A session with nothing parked is not waiting
// for the clock — it is waiting on something the clock will not deliver — so
// the Host keeps ticking rather than sleeping.
func (session *Session) waitBeforeNextRound() (time.Duration, bool) {
	deadline, dialog := session.Client.modalDeadline(false)
	parked := dialog
	if dialog && deadline.IsZero() {
		return wipicrt.MinGuestFramePeriod, true
	}
	if !dialog {
		deadline, parked = session.Client.NextDeadline()
	}
	if !parked {
		return 0, false
	}
	wait := deadline.Sub(session.Client.Now())
	if wait <= 0 {
		return 0, false
	}
	return wait, true
}

// GuestElapsed is how much guest time has passed since the session started.
// Hosts recording audio timestamp with it so a batched run records the guest's
// timeline rather than the Host's.
func (session *Session) GuestElapsed() time.Duration {
	if session == nil || session.Client == nil {
		return 0
	}
	return session.Client.runtime.GuestElapsed()
}

// Pause and Resume are the Jlet lifecycle a Host drives when the page that was
// watching goes away and comes back. See Client.PauseApp for why running guest
// code here is safe and the teardown's problem is not this one.
//
// **A callback that fails does not end the game.** This is the one rule that
// had to be measured rather than reasoned: driving the pair across the local
// 266-archive set killed five titles that had run perfectly well without it —
// two threw NullPointerException inside their own resumeApp, one reached a
// kernel slot this platform does not implement, and two asked for a sound file
// their archive does not carry. Every one of them was a title that had been
// running fine, and the callback is a courtesy the Host pays rather than
// something the game asked for. So a failure here is logged and counted and
// the session carries on exactly as it did before the calls existed. The
// alternative is a phone that ends somebody's game every time it backgrounds
// the page.
//
// A guest that *exits* inside one is different: that is the title deciding to
// end, and it reaches the Host as it does from anywhere else.
func (session *Session) Pause(ctx context.Context) error {
	if session == nil || session.Client == nil {
		return nil
	}
	return session.Client.lifecycleResult(session.Client.PauseApp(ctx), "pauseApp")
}

func (session *Session) Resume(ctx context.Context) error {
	if session == nil || session.Client == nil {
		return nil
	}
	return session.Client.lifecycleResult(session.Client.ResumeApp(ctx), "resumeApp")
}

func (client *Client) lifecycleResult(err error, callback string) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrGuestExited):
		return err
	}
	client.Log("KTF lifecycle callback failed", "callback", callback, "error", err)
	if runtime := client.runtime; runtime != nil {
		runtime.CountDiagnostic("lifecycle callback failed")
	}
	return nil
}

// HasPointer reports whether this title wrote anything a touch would reach;
// see Client.HasPointer for why a Host is told rather than left to guess.
func (session *Session) HasPointer() bool {
	if session == nil || session.Client == nil {
		return false
	}
	return session.Client.HasPointer()
}

// SendPointer delivers a pointer event to the card stack. See
// Client.SendPointer for why this does not go through the event queue.
func (session *Session) SendPointer(ctx context.Context, eventType, x, y int32) error {
	if session == nil || session.Client == nil {
		return fmt.Errorf("KTF session is not started")
	}
	return session.Client.SendPointer(ctx, eventType, x, y)
}

// SetSpeed scales how fast the game runs; see Client.SetSpeed. A Host may
// change it between ticks while the game is running.
func (session *Session) SetSpeed(multiplier float64) {
	if session == nil {
		return
	}
	session.Client.SetSpeed(multiplier)
}

// Speed reports the current multiplier.
func (session *Session) Speed() float64 {
	if session == nil {
		return 1
	}
	return session.Client.Speed()
}

// NextDeadline reports when the earliest parked guest work — a sleeping
// thread, a pending timer — becomes due, and whether any is parked. A Tick
// that reports no progress has found nothing due yet; a Host idles until this
// instant rather than polling, and stops ticking when nothing is parked at
// all, because then the guest is waiting on something the clock will not
// deliver.
func (session *Session) NextDeadline() (time.Time, bool) {
	if session == nil || session.Client == nil {
		return time.Time{}, false
	}
	if deadline, open := session.Client.modalDeadline(false); open {
		return deadline, !deadline.IsZero()
	}
	return session.Client.NextDeadline()
}

// SkipToNextDeadline jumps a manual clock forward to the next deadline and
// reports whether it moved; see Client.SkipToNextDeadline. A session on the
// wall clock always reports false.
func (session *Session) SkipToNextDeadline() bool {
	if session == nil || session.Client == nil {
		return false
	}
	if deadline, open := session.Client.modalDeadline(true); open {
		manual, ok := session.Client.Clock.(interface {
			Now() time.Time
			Set(time.Time)
		})
		if !ok || deadline.IsZero() || !deadline.After(manual.Now()) {
			return false
		}
		manual.Set(deadline)
		return true
	}
	return session.Client.SkipToNextDeadline()
}

// Close gives the active Jlet its unconditional destroy callback, then aborts
// every parked guest thread worker so their goroutines exit. The callback runs
// first because stopped workers make every later guest entry unsafe. The
// session cannot tick afterwards.
func (session *Session) Close() {
	if session == nil || session.Client == nil {
		return
	}
	// Teardown remains guaranteed if guest cleanup panics. Whatever was still
	// sounding stops with the session, and the outer defer still stops workers
	// if stopping an audio sink also panics.
	defer session.Client.StopThreads()
	defer session.Client.Audio.StopAll()
	// WIPI transitions a Jlet to destroyed through destroyApp. A callback
	// failure cannot refuse an unconditional close, but keeping it in the
	// lifecycle diagnostics explains cleanup a title could not finish.
	timeout := min(session.Client.WaitAllowance(), backend.EndingBound)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_ = session.Client.lifecycleResult(session.Client.DestroyApp(ctx), jletDestroyApp)
}

// Frame exposes the last flushed RGBA frame with its size and flush count.
func (session *Session) Frame() ([]byte, int, int, uint32) {
	if session == nil {
		return nil, 0, 0, 0
	}
	return session.Client.Frame()
}

// Screen answers the screen the title is running on; see Client.Screen.
func (session *Session) Screen() (int, int) {
	if session == nil {
		return wipicrt.RuntimeDisplayPixelWidth, wipicrt.RuntimeDisplayPixelHeight
	}
	return session.Client.Screen()
}

// FrameDigest fingerprints the current screen without copying it; see
// Client.FrameDigest. A route uses it to tell a settled screen from an
// animating one.
func (session *Session) FrameDigest() uint64 {
	if session == nil {
		return 0
	}
	return session.Client.FrameDigest()
}

// Flushes reports how many frames the session has flushed, without copying
// the frame itself.
func (session *Session) Flushes() uint32 {
	if session == nil {
		return 0
	}
	return session.Client.Flushes()
}

// SendKey forwards one WIPI key event to the pushed display cards.
func (session *Session) SendKey(ctx context.Context, eventType, key int32) error {
	if session == nil || session.Client == nil {
		return fmt.Errorf("KTF session is not started")
	}
	return session.Client.SendKey(ctx, eventType, key)
}
