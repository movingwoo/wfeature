package lgt

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/movingwoo/wfeature/internal/armcore"
	"github.com/movingwoo/wfeature/internal/backend"
)

// `java/lang/Thread`, which an AOT Java title's game loop runs on.
//
// A Clet is called by the platform and returns; a Java title starts a thread in
// `startApp` and never comes back out of it. **So a thread here cannot be a
// call**: its guest stack has to survive across frames, and the platform has to
// be able to stop it in the middle and resume it later. That is a goroutine
// with a private ARM stack, exactly the arrangement the KTF platform reached
// for the same reason: the Host grants one step slice and blocks until the
// thread parks — its budget spent, or a `sleep` it asked for — so guest state
// is never touched by two goroutines at once, and a loop that never returns
// still advances a slice per tick.
//
// The thread object is the module's; what stands behind it is here, keyed by
// that object, like every other platform class's state.

const (
	javaThreadClass = "java/lang/Thread"
	// javaThreadStackBase is where a guest thread's stack is mapped, above the
	// Clet stack and below the sentinel return address.
	javaThreadStackBase uint32 = 0x41000000
	javaThreadStackSize uint64 = 1 << 20
	// maxJavaThreads bounds how many guest threads run at once, and so how
	// many stacks are ever mapped for them, which is also the most a
	// checkpoint may hold. The local Java titles run one or two at once; a
	// title running hundreds is looping, not threading. See startJavaWorker.
	maxJavaThreads = 16
	// javaOutOfMemoryClass is what a start past maxJavaThreads throws: the
	// thread could not be given the memory it runs on.
	javaOutOfMemoryClass = "java/lang/OutOfMemoryError"
	// javaThreadSliceSteps is how far one thread runs in a tick before it is
	// parked. A loop that sleeps parks sooner; one that never sleeps still
	// yields, so a runaway thread cannot hold the frame.
	javaThreadSliceSteps = 4_000_000
	// javaThreadRunMethod is what a thread runs, on the Runnable it was built
	// with or on itself.
	javaThreadRunMethod = "run"
)

var (
	errJavaThreadsStopped = errors.New("LGT guest threads are stopped")
	// errJavaThreadLimit is startJavaWorker finding every stack taken and no
	// room for another; javaThreadStart turns it into the title's exception.
	errJavaThreadLimit = fmt.Errorf("%d guest threads are already running", maxJavaThreads)
)

// javaThread is one guest thread: the object the module allocated, what it
// runs, and the goroutine it runs on once started.
type javaThread struct {
	object   uint32
	runnable uint32
	worker   *javaWorker
	// priority is what the title asked for, which nothing here schedules on;
	// see javaThreadSetPriority.
	priority int32
	// interrupted is an interrupt the thread has not yet been thrown: the next
	// sleep, wait or join it makes throws InterruptedException and clears it.
	// See javaThreadInterrupt.
	interrupted bool
}

type javaWorker struct {
	armThread *armcore.Thread
	stackBase uint32
	grant     chan context.Context
	events    chan javaWorkerEvent
	// wakeAt is when this thread is eligible for another slice, **on the
	// guest's own clock**: zero for one that spent its budget, and the
	// deadline of the wait for one that parked inside `sleep`. The guest clock
	// is the only one a title's pace is set against here — the wall clock
	// belongs to the Host, which decides how fast the guest clock runs.
	wakeAt time.Duration
	done   bool
	// yields counts the yields this slice has made without parking. See
	// javaYieldBurst.
	yields int
	// monitors is how many locks this thread holds, and renewals how many
	// windows it has been granted while holding one. A thread inside a
	// synchronized body is not parked, because nothing else may run there.
	monitors int
	renewals int
	// Exception regions and call depth belong to this suspended guest thread.
	tryFrames  []javaTryFrame
	tryBuffers []uint32
	callDepth  int
	// waitSite is the address the thread last slept from, waits how many
	// sleeps in a row came from it, and waitReported whether that wait has
	// been reported. See noteJavaWait.
	waitSite     uint32
	waits        int
	waitReported bool
	// waiting is the `Object.wait` this thread is parked inside, when it is in
	// one: the object whose lock it gave up and how many levels of it. Both are
	// locals of the call the thread is suspended in, and a checkpoint cannot
	// reach a local, so they are kept here for as long as the wait lasts.
	waiting javaWaitRecord
	// restored is what a thread rebuilt from a checkpoint owes, until its
	// first slice performs it. A second checkpoint taken before that slice
	// records the same continuation again rather than a thread that never ran.
	restored []javaCallState
}

// javaWaitRecord is what a thread parked in `Object.wait` has to take back
// before the call returns.
type javaWaitRecord struct {
	active bool
	object uint32
	depth  int
}

type javaWorkerEvent struct {
	done bool
	err  error
}

// javaThreadConstructor is `Thread(Runnable)`. Nothing starts here: the
// specification's constructor only records what the thread will run. **It is
// not counted against maxJavaThreads**, because a thread built and not started
// takes no stack; the bound is at the start, the one place a stack is handed
// out, which a Thread subclass the module builds without this constructor also
// goes through.
func javaThreadConstructor(
	client *Client, _ context.Context, _ *armcore.Thread, arguments []uint32,
) (uint32, error) {
	runtime := client.javaRuntimeState()
	runnable := arguments[0]
	if len(arguments) > 1 && arguments[1] != 0 {
		runnable = arguments[1]
	}
	runtime.threads[arguments[0]] = &javaThread{object: arguments[0], runnable: runnable}
	if client.logger != nil {
		client.logger.Debug("LGT java thread built", "thread", arguments[0], "runnable", runnable)
	}
	return 0, nil
}

// javaThreadStart is `Thread.start()`: the thread becomes live and its `run`
// is entered on the next slice the session grants.
//
// **A start past maxJavaThreads throws `OutOfMemoryError`** rather than ending
// the session. The specification gives `start` no bound and no failure of its
// own, so running out of threads is the machine running out of the memory a
// thread runs on, which is the error the language has for that. A title that
// catches it carries on without the thread; uncaught, it goes the way of any
// other exception (see uncaught.go), and the threads already running go on.
// The thread is left unstarted, so a later start can still succeed.
func javaThreadStart(
	client *Client, _ context.Context, armThread *armcore.Thread, arguments []uint32,
) (uint32, error) {
	runtime := client.javaRuntimeState()
	thread, known := runtime.threads[arguments[0]]
	if !known {
		// A Thread subclass the module built without the constructor this
		// platform sees runs itself, which is what `Thread.run` does.
		thread = &javaThread{object: arguments[0], runnable: arguments[0]}
	}
	if thread.worker != nil {
		return 0, fmt.Errorf("the thread at %#x is already started", arguments[0])
	}
	worker, err := client.startJavaWorker(thread)
	if errors.Is(err, errJavaThreadLimit) {
		if client.logger != nil {
			client.logger.Debug("LGT java thread start refused", "thread", arguments[0], "running", maxJavaThreads)
		}
		return 0, client.throwJavaPlatform(armThread, javaOutOfMemoryClass, ": "+err.Error())
	}
	if err != nil {
		return 0, err
	}
	thread.worker = worker
	runtime.threads[arguments[0]] = thread
	return 0, nil
}

// javaThreadSleep is `Thread.sleep(long)`. **The wait is the guest's own pace**
// — a game loop is written as work, repaint, sleep — so it parks the thread
// until the deadline rather than returning at once, which is what makes a title
// run at the speed it was written for instead of as fast as the host will go.
//
// A sleep declared outside a guest thread has nothing to park: the platform's
// own thread is the one inside the call, and blocking it would stop the Host
// rather than the guest. That one advances the guest clock instead, which is
// what the wait was for.
//
// **An interrupt ends a sleep with InterruptedException**, as CLDC 1.1 and the
// KTF and SKT runtimes (internal/jvm) have it: one already pending throws
// before the thread sleeps at all, and one that arrives while it sleeps wakes
// it (javaThreadInterrupt) to throw when its turn comes. Either way the
// interrupt is spent.
func javaThreadSleep(
	client *Client, _ context.Context, thread *armcore.Thread, arguments []uint32,
) (uint32, error) {
	// A long is two words, low first, and a sleep is a small number of
	// milliseconds — the high word is carried so a title that passes a real
	// 64-bit value is not slept for a fraction of it.
	milliseconds := uint64(arguments[0]) | uint64(arguments[1])<<32
	if milliseconds > uint64(time.Hour/time.Millisecond) {
		return 0, fmt.Errorf("a sleep of %d milliseconds", milliseconds)
	}
	if client.takeJavaInterrupt() {
		return 0, client.throwJavaInterrupted(thread, "sleep")
	}
	wait := time.Duration(milliseconds) * time.Millisecond
	worker := client.activeJavaWorker
	if worker == nil {
		_ = client.clock.advance(wait)
		return 0, nil
	}
	worker.wakeAt = client.clock.now() + wait
	worker.yields = 0
	client.noteJavaWait(worker, thread)
	if err := worker.park(); err != nil {
		return 0, err
	}
	if client.takeJavaInterrupt() {
		return 0, client.throwJavaInterrupted(thread, "sleep")
	}
	return 0, nil
}

// javaInterruptedClass is what an interrupted sleep, wait or join throws.
const javaInterruptedClass = "java/lang/InterruptedException"

// javaThreadInterrupt is `Thread.interrupt()`, slot 12. The slot is the
// declaration-order rule's, between run at 11 and the isAlive anchor at 13.
//
// What it does is CLDC 1.1's, as the KTF and SKT runtimes (internal/jvm) give
// it: **the thread's interrupt is set, and a thread parked in a sleep, a wait
// or a join is woken** to throw InterruptedException there; a thread doing
// anything else throws it from the next sleep, wait or join it makes. Nothing
// else reads the flag — CLDC 1.1 has no `isInterrupted` — and a thread that is
// not running keeps it like the runtimes do, so a thread interrupted before it
// is started throws from its first sleep.
//
// Waking is making the thread eligible for its next slice: its sleep or timed
// wait is cut short, and the call it is parked in throws when it resumes.
func javaThreadInterrupt(
	client *Client, _ context.Context, _ *armcore.Thread, arguments []uint32,
) (uint32, error) {
	runtime := client.javaRuntimeState()
	target, known := runtime.threads[arguments[0]]
	if !known {
		// A Thread subclass the module built without the constructor this
		// platform sees stands for itself, the way javaThreadStart takes one.
		target = &javaThread{object: arguments[0], runnable: arguments[0]}
		runtime.threads[arguments[0]] = target
	}
	target.interrupted = true
	if worker := target.worker; worker != nil && !worker.done && worker != client.activeJavaWorker {
		worker.wakeAt = 0
	}
	if client.logger != nil {
		client.logger.Debug("LGT java thread interrupted", "thread", arguments[0])
	}
	return 0, nil
}

// javaRunningThread answers the Thread record of whatever is running: the
// guest thread in its slice, or the platform's own thread once a title has
// asked for its Thread object (javaCurrentThread). It is nil for the
// platform's thread before that, which nothing can have interrupted.
func (client *Client) javaRunningThread() *javaThread {
	runtime := client.javaRun
	if runtime == nil {
		return nil
	}
	if worker := client.activeJavaWorker; worker != nil {
		for _, thread := range runtime.threads {
			if thread != nil && thread.worker == worker {
				return thread
			}
		}
		return nil
	}
	if runtime.mainThread == 0 {
		return nil
	}
	return runtime.threads[runtime.mainThread]
}

// javaInterruptPending reports whether the running thread holds an interrupt,
// without spending it.
func (client *Client) javaInterruptPending() bool {
	thread := client.javaRunningThread()
	return thread != nil && thread.interrupted
}

// takeJavaInterrupt spends the running thread's interrupt, and reports
// whether there was one.
func (client *Client) takeJavaInterrupt() bool {
	thread := client.javaRunningThread()
	if thread == nil || !thread.interrupted {
		return false
	}
	thread.interrupted = false
	return true
}

// javaInterruptUndelivered reports whether a guest thread is parked in a sleep,
// a wait or a join with an interrupt it has not yet been thrown. The throw is
// what its next slice does; a checkpoint taken before that would restore the
// thread inside the call's remainder, which completes the call and has no
// exception to throw, so the capture is refused as busy until it has run —
// at most the round that wakes it.
//
// A yield is counted with the sleep it shares a remainder with; refusing one
// costs the same round.
func (client *Client) javaInterruptUndelivered() bool {
	runtime := client.javaRun
	if runtime == nil {
		return false
	}
	for _, thread := range runtime.threads {
		if thread == nil || !thread.interrupted || thread.worker == nil || thread.worker.done {
			continue
		}
		if client.javaWorkerBlocked(thread.worker) {
			return true
		}
	}
	return false
}

// javaWorkerBlocked reports whether a parked thread's innermost platform call
// is one an interrupt ends: a sleep or a yield, a wait, or a join.
func (client *Client) javaWorkerBlocked(worker *javaWorker) bool {
	var remainder javaRemainder
	switch {
	case len(worker.restored) != 0:
		remainder = javaRemainder(worker.restored[len(worker.restored)-1].Remainder)
	case worker.armThread == nil || len(worker.armThread.LiveContexts()) <= 1:
		return false
	default:
		frames, err := client.core.InspectParkedCalls(worker.armThread, nil)
		if err != nil || len(frames) == 0 {
			return false
		}
		if remainder, err = client.javaFrameRemainder(frames[len(frames)-1], true); err != nil {
			return false
		}
	}
	switch remainder {
	case javaRemainderResult, javaRemainderWait, javaRemainderJoin:
		return true
	}
	return false
}

// throwJavaInterrupted throws what an interrupted sleep, wait or join throws,
// with the message the KTF and SKT runtimes give it.
func (client *Client) throwJavaInterrupted(thread *armcore.Thread, call string) error {
	if client.logger != nil {
		client.logger.Debug("LGT java thread interrupted out of a call", "call", call)
	}
	return client.throwJavaPlatform(thread, javaInterruptedClass, ": thread interrupted")
}

// javaStallSleeps is how many sleeps at one call site make a wait worth
// reporting. A game loop sleeps at the same site every frame and is not
// stalled, so the count is high enough to be seconds of guest time rather than
// a busy loop's worth.
const javaStallSleeps = 500

// noteJavaWait reports a thread that has been sleeping in the same place for a
// long time, once, with the guest call stack of the wait.
//
// **A title that waits for something that never happens looks exactly like a
// title that has stopped**, and the trace of it is three lines repeating: the
// sleep says nothing about which of the title's own methods is waiting or what
// it is waiting for. The stack does, and the wait is the only moment when
// taking one costs nothing — the thread is parked either way.
func (client *Client) noteJavaWait(worker *javaWorker, thread *armcore.Thread) {
	if client.logger == nil || thread == nil {
		return
	}
	site, err := thread.Register(armcore.RegisterLR)
	if err != nil {
		return
	}
	if site != worker.waitSite {
		worker.waitSite, worker.waits, worker.waitReported = site, 0, false
		return
	}
	worker.waits++
	if worker.waits != javaStallSleeps || worker.waitReported {
		return
	}
	worker.waitReported = true
	client.logger.Debug("LGT java thread is waiting in one place",
		"sleeps", worker.waits, "stack", client.javaBacktraceLine(thread))
}

// javaThreadYield is `Thread.yield()`: a hint that something else may run.
//
// **It only parks when there is something else to run.** Parking ends the
// thread's slice, and a slice is granted once a tick — so a yield with nobody
// to hand to costs a whole tick of guest time for a call that on a handset
// returns immediately. One local title's frame loop is `work; repaint;
// yield; sleep(100)`, one yield and one sleep per frame, and it was being
// charged 150ms of guest time for the 100 it asked for: **a third of that
// title's frame rate was going into a hint with no other thread to give the
// turn to.** It reads as "the game is just slow", and it moves with the
// session tick rather than with anything the game does.
//
// A title that really has two threads still hands over, which is what the
// call is for. The step budget, not this, is what stops a runaway loop from
// holding the frame.
func javaThreadYield(
	client *Client, _ context.Context, _ *armcore.Thread, _ []uint32,
) (uint32, error) {
	worker := client.activeJavaWorker
	if worker == nil {
		return 0, nil
	}
	if !client.otherJavaWorkerReady(worker) && worker.yields < javaYieldBurst {
		worker.yields++
		return 0, nil
	}
	worker.yields = 0
	worker.wakeAt = 0
	return 0, worker.park()
}

// javaYieldBurst is how many times a thread may yield inside one slice before
// it is parked anyway. **A loop that yields is not always a frame loop.** One
// local title spins on `yield` while it waits for something, and letting that
// through unparked spends the whole slice budget every tick — measured, four
// million instructions a tick against the twenty thousand the title was doing
// before, and the run took minutes instead of seconds. The bound keeps the
// frame loop's single yield free while a spin still parks almost at once, and
// the counter is per slice: it is cleared wherever the thread parks.
const javaYieldBurst = 8

// serviceJavaKeyWorkers lets a key callback waiting on a worker make progress.
// Compiler boundaries provide a safe point outside an ARM execution quantum;
// this does not change their guest return value or the overall step ceiling.
func (client *Client) serviceJavaKeyWorkers(ctx context.Context) error {
	runtime := client.javaRun
	if runtime == nil || !runtime.keyCallback || client.activeJavaWorker != nil {
		return nil
	}
	runtime.keyChecks++
	if runtime.keyChecks < 64 {
		return nil
	}
	runtime.keyChecks = 0
	// Preserve the scheduler's indivisible synchronized regions. A worker
	// cannot acquire a monitor still held by this suspended callback.
	for _, monitor := range runtime.monitors {
		if monitor.platform && monitor.count > 0 {
			return nil
		}
	}
	_, err := client.ServiceJavaThreads(ctx)
	return err
}

// otherJavaWorkerReady reports whether some other guest thread could run now,
// which is what decides whether a yield has anywhere to go.
func (client *Client) otherJavaWorkerReady(yielding *javaWorker) bool {
	if client.javaRun == nil {
		return false
	}
	now := client.clock.now()
	for _, worker := range client.javaRun.workers {
		if worker == yielding || worker.done {
			continue
		}
		if worker.wakeAt == 0 || worker.wakeAt <= now {
			return true
		}
	}
	return false
}

// javaCurrentThread is `Thread.currentThread()`. It answers the object the
// running thread was built from, and for the platform's own thread — the one a
// frame is painted on — a Thread of its own, because a title that asks there
// still has to be given one it can call methods on.
func javaCurrentThread(
	client *Client, _ context.Context, _ *armcore.Thread, _ []uint32,
) (uint32, error) {
	runtime := client.javaRuntimeState()
	if worker := client.activeJavaWorker; worker != nil {
		for _, thread := range runtime.threads {
			if thread.worker == worker {
				return thread.object, nil
			}
		}
	}
	if runtime.mainThread == 0 {
		class, err := client.preparePlatformJavaClass(javaThreadClass)
		if err != nil {
			return 0, err
		}
		object, err := client.allocateJavaObject(class)
		if err != nil {
			return 0, err
		}
		runtime.mainThread = object
		runtime.threads[object] = &javaThread{object: object, runnable: object}
	}
	return runtime.mainThread, nil
}

// startJavaWorker maps a private stack, derives the logical ARM thread, and
// starts the goroutine that will enter `run` on its first slice.
//
// **A finished thread's stack is taken by the next thread to start.** Stacks
// are mapped one after another and never unmapped, so mapping one per start
// ran a title that starts a thread per scene out of address space after a few
// thousand starts, and past maxJavaThreads stacks its checkpoints stopped
// loading. A stack is free when no thread this platform still holds runs on
// it; it is cleared on reuse, so the thread finds the zeros a fresh mapping
// has rather than the words the last one left, which the collector would also
// read as references.
//
// **maxJavaThreads is enforced here and nowhere else**, as a bound on stacks:
// with none free and that many mapped, the start is refused with
// errJavaThreadLimit. Every start comes through here whatever built the
// thread, and a checkpoint records the stacks mapped, so the number a title
// can reach is by construction one a checkpoint restores.
//
// **A thread that has ended gives its stack back here**, whichever call saw it
// end. A round drops the threads that ended in it, but a thread can also end
// inside a call of the platform's own thread — the wait that ran it, or the
// lock that thread took back from it — and a startApp that starts a loader and
// waits for it, once per resource, never reaches a round: counting those as
// running refused the seventeenth load with every thread finished.
func (client *Client) startJavaWorker(thread *javaThread) (*javaWorker, error) {
	runtime := client.javaRuntimeState()
	runtime.dropFinishedJavaWorkers()
	stack, reused := runtime.threadStacks, false
	for index := 0; index < runtime.threadStacks && !reused; index++ {
		base := javaThreadStackBase + uint32(index)*uint32(javaThreadStackSize)
		taken := false
		for _, worker := range runtime.workers {
			if worker.stackBase == base {
				taken = true
				break
			}
		}
		if !taken {
			stack, reused = index, true
		}
	}
	if !reused && runtime.threadStacks >= maxJavaThreads {
		return nil, errJavaThreadLimit
	}
	base := javaThreadStackBase + uint32(stack)*uint32(javaThreadStackSize)
	if reused {
		// Only the pages the last thread touched hold anything; the rest
		// still read as zero and are left uncommitted.
		memory := client.core.Memory()
		for _, region := range memory.CommittedRegions(armcore.PermissionReadWrite) {
			start := max(uint64(region.Base), uint64(base))
			end := min(uint64(region.Base)+region.Size, uint64(base)+javaThreadStackSize)
			if start >= end {
				continue
			}
			if err := memory.Write(uint32(start), make([]byte, end-start)); err != nil {
				return nil, fmt.Errorf("clear an LGT guest thread stack: %w", err)
			}
		}
	} else {
		if err := client.core.Memory().Map(base, javaThreadStackSize, armcore.PermissionReadWrite); err != nil {
			return nil, fmt.Errorf("map an LGT guest thread stack: %w", err)
		}
		runtime.threadStacks++
	}
	initial := armcore.NewContext()
	initial.Registers[armcore.RegisterSP] = base + uint32(javaThreadStackSize)
	worker := &javaWorker{
		armThread: armcore.NewThread(initial),
		stackBase: base,
		grant:     make(chan context.Context),
		events:    make(chan javaWorkerEvent, 1),
	}
	client.installJavaWorkerHook(worker)
	runtime.workers = append(runtime.workers, worker)
	go client.runJavaWorker(thread, worker)
	return worker, nil
}

// dropFinishedJavaWorkers takes the threads that have ended off the list.
// Their goroutines are gone and their Thread objects keep the record that
// answers isAlive, so nothing reads them here again; what is left is the
// threads a checkpoint has to restore, one to a stack.
//
// The list is built again rather than compacted: a round walks the list it
// started with, and the thread starting this one may be in it.
func (runtime *javaRuntime) dropFinishedJavaWorkers() {
	finished := false
	for _, worker := range runtime.workers {
		if worker == nil || worker.done {
			finished = true
			break
		}
	}
	if !finished {
		return
	}
	live := make([]*javaWorker, 0, len(runtime.workers))
	for _, worker := range runtime.workers {
		if worker != nil && !worker.done {
			live = append(live, worker)
		}
	}
	runtime.workers = live
}

// runJavaWorker is the worker goroutine: wait for the first slice, then enter
// the Runnable's own `run` and stay inside it for as long as the title does.
func (client *Client) runJavaWorker(thread *javaThread, worker *javaWorker) {
	ctx, ok := <-worker.grant
	if !ok {
		return
	}
	// The monitors this thread holds have to be released whatever ended it, so
	// the run is wrapped rather than deferred over the function: a panic that
	// skipped the release would leave every other thread waiting on a lock
	// nobody owns. See backend.GuestPanic for why a panic becomes this
	// worker's error rather than the process's exit.
	var err error
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				err = backend.GuestPanic(client.logger, "LGT guest thread", recovered)
			}
		}()
		// A timer's thread runs the one task it was started for; see
		// java_timer.go.
		if timer := client.javaTimerRunBy(thread); timer != nil {
			err = client.runJavaTimerTask(ctx, worker, timer, thread)
			return
		}
		err = client.callJavaRunnable(ctx, worker.armThread, thread.runnable)
	}()
	client.releaseJavaMonitors(worker)
	if client.logger != nil {
		client.logger.Debug("LGT java worker finished", "worker", fmt.Sprintf("%p", worker), "error", err)
	}
	worker.events <- javaWorkerEvent{done: true, err: err}
}

// callJavaRunnable enters the `run` of whatever a Runnable reference stands
// for, on the ARM thread it is given. A thread's own body reaches it through
// the worker's stack; a Runnable handed to `callSerially` reaches it on the
// platform's own thread, which is the same call.
func (client *Client) callJavaRunnable(
	ctx context.Context, armThread *armcore.Thread, runnable uint32,
) error {
	class, known := client.javaClassOfObject(runnable)
	if !known {
		return fmt.Errorf("the runnable at %#x is not an object this platform issued", runnable)
	}
	body, owner := client.javaRunnableBody(class)
	if body == 0 {
		return fmt.Errorf("%s declares no %s", class.Name, javaThreadRunMethod)
	}
	if _, err := client.callOn(ctx, armThread, body, []uint32{runnable}); err != nil {
		// The language says an exception nothing catches ends the thread, and
		// this is the thread. See uncaught.go.
		return client.absorbUncaughtCallback(javaThreadRunMethod,
			fmt.Errorf("run %s.%s at %#x: %w", owner, javaThreadRunMethod, body, err))
	}
	return nil
}

// javaRunnableBody answers the entry point of a Runnable's own `run`, and the
// class that declares it, or zero when its class gives it none.
func (client *Client) javaRunnableBody(class *javaRuntimeClass) (uint32, string) {
	if method, named, ok := client.findJavaMethod(class.Record, javaThreadRunMethod); ok {
		return method.Body, named
	}
	if slot, ok := client.javaInterfaceMethod(class, javaRunnableInterface, 0); ok {
		// A class the compiler laid out itself declares no members at all, and
		// its record says where `java/lang/Runnable` sits in its own dispatch
		// table instead. See readJavaInterfaces.
		return slot, class.Name
	}
	return 0, class.Name
}

// javaRunnableInterface is the one interface whose contract names a method by
// position: it declares `run()V` and nothing else, so the slot its entry gives
// is that method.
const javaRunnableInterface = "java/lang/Runnable"

// javaThreadSlotRun is `run()`, Thread's second method: slot 11, between the
// start at 10 and the interrupt at 12 the rule puts beside it.
const javaThreadSlotRun = 11

// javaThreadRun is `Thread.run()`, slot 11, called as a method rather than
// entered by a start: the `run` of the Runnable the thread was built with, on
// the calling thread, and nothing at all for a thread built with none — which
// is what the class library's own run does, and what a Thread subclass that
// calls `super.run()` from its own reaches. An exception the Runnable throws
// and does not catch is the caller's, thrown on from this call.
//
// The slot is the declaration-order rule's: start at 10 and isAlive at 13 are
// anchors either side of it.
func javaThreadRun(
	client *Client, ctx context.Context, thread *armcore.Thread, arguments []uint32,
) (uint32, error) {
	record, known := client.javaRuntimeState().threads[arguments[0]]
	// A timer's thread was built with no Runnable of the title's; the task it
	// is running is the timer's to run, not the caller's (java_timer.go).
	if !known || record.runnable == 0 || record.runnable == arguments[0] || client.javaTimerRunBy(record) != nil {
		// A thread built with no Runnable stands for itself here
		// (javaThreadConstructor), and its own run is the one being asked.
		return 0, nil
	}
	return 0, client.runJavaTarget(ctx, thread, record.runnable)
}

// runJavaTarget runs a thread's Runnable on the calling thread. A Thread
// handed over as the Runnable is asked through its own run slot, so a title's
// own Thread subclass answers itself and a platform one runs its own Runnable
// in turn.
func (client *Client) runJavaTarget(ctx context.Context, thread *armcore.Thread, runnable uint32) error {
	class, known := client.javaClassOfObject(runnable)
	if !known {
		return fmt.Errorf("the runnable at %#x is not an object this platform issued", runnable)
	}
	if client.javaClassReaches(class, javaThreadClass) {
		_, err := client.javaCallVirtual(ctx, thread, runnable, javaThreadSlotRun)
		return err
	}
	body, owner := client.javaRunnableBody(class)
	if body == 0 {
		return fmt.Errorf("%s declares no %s", class.Name, javaThreadRunMethod)
	}
	if _, err := client.callOn(ctx, thread, body, []uint32{runnable}); err != nil {
		return client.rethrowFromCallback(thread,
			fmt.Errorf("run %s.%s at %#x: %w", owner, javaThreadRunMethod, body, err))
	}
	return nil
}

// javaThreadNormPriority is NORM_PRIORITY, what a thread runs at until a title
// sets another.
const javaThreadNormPriority = 5

// javaThreadGetPriority is `Thread.getPriority()`, slot 15, one past the
// setPriority anchor at 14: what setPriority kept, and NORM_PRIORITY for a
// thread nothing set one on — the answer the KTF and SKT runtimes give, whose
// threads start with none recorded either.
func javaThreadGetPriority(
	client *Client, _ context.Context, _ *armcore.Thread, arguments []uint32,
) (uint32, error) {
	thread, known := client.javaRuntimeState().threads[arguments[0]]
	if !known || thread.priority == 0 {
		return javaThreadNormPriority, nil
	}
	return uint32(thread.priority), nil
}

// javaThreadActiveCount is the static `Thread.activeCount()`, answered the way
// the KTF and SKT runtimes answer it: every thread object this platform holds
// that is started and still running, and the platform's own thread once a title
// has asked for its Thread object (javaCurrentThread), and never less than one,
// because something is running the call. The specification counts the current
// thread group, and this platform has the one.
func javaThreadActiveCount(
	client *Client, _ context.Context, _ *armcore.Thread, _ []uint32,
) (uint32, error) {
	runtime := client.javaRuntimeState()
	count := uint32(0)
	for object, thread := range runtime.threads {
		if thread == nil {
			continue
		}
		running := thread.worker != nil && !thread.worker.done
		if running || object != 0 && object == runtime.mainThread {
			count++
		}
	}
	if count == 0 {
		count = 1
	}
	return count, nil
}

// javaInterfaceMethod answers the address in a class's own dispatch table for
// one method of an interface the class implements, by the slot the record's
// interface table gives. The index is the method's position within the
// interface, which only a one-method interface makes obvious — see
// readJavaInterfaces for why nothing else is resolved this way.
func (client *Client) javaInterfaceMethod(
	class *javaRuntimeClass, name string, index uint32,
) (uint32, bool) {
	for _, implemented := range class.Record.Interfaces {
		if implemented.Name != name {
			continue
		}
		slot := implemented.Slot + index
		if class.VTable == 0 || slot >= class.Slots {
			return 0, false
		}
		body, err := client.readWord(class.VTable + 4 + slot*4)
		if err != nil || body == 0 {
			return 0, false
		}
		if client.logger != nil {
			client.logger.Debug("LGT java interface method resolved",
				"class", class.Name, "interface", name, "slot", slot, "body", body)
		}
		return body, true
	}
	return 0, false
}

// javaInterfaceTable answers where in a receiver's own dispatch table the
// methods of one interface begin, which is what `invokeinterface` needs and
// what nothing else on this platform can work out: a class's vtable numbers a
// method by where the *class* declares it, and an interface call site knows
// only the interface and the method's position within it.
//
// The class record's interface table is what closes the gap — each entry names
// an interface and the vtable slot its methods start at — and the answer is
// the receiver's vtable biased by that slot, because the call site reads the
// method out of `answer + 4` and the interface's later methods out of `+8` and
// `+0xc`. That is the same `vtable + 4 + 4n` a virtual call site uses, shifted
// so that `n` counts from the interface's first method instead of the class's.
//
// **An interface a superclass implements counts**, so the walk goes up the
// chain; a class that implements the interface nowhere is a failure rather
// than a zero, because a zero is an address the call site would then read.
func (client *Client) javaInterfaceTable(receiver, namePointer uint32) (uint32, error) {
	if receiver == 0 {
		return 0, fmt.Errorf("an interface call has no receiver")
	}
	class, known := client.javaClassOfObject(receiver)
	if !known {
		return 0, fmt.Errorf("the receiver at %#x is not an object issued here", receiver)
	}
	name, ok := client.readPrintableString(namePointer)
	if !ok {
		return 0, fmt.Errorf("the interface at %#x has no name", namePointer)
	}
	return client.javaInterfaceBase(class, name)
}

// javaInterfaceBase is javaInterfaceTable for a class and an interface name
// this platform already holds: the address an interface's method n is read
// from at `answer + 4 + 4n`, which is how the platform itself reaches a
// method a title's class implements an interface with (java_data_input.go).
func (client *Client) javaInterfaceBase(class *javaRuntimeClass, name string) (uint32, error) {
	for owner := class; owner != nil; owner = owner.Super {
		// A platform class's table is the one this platform gives it
		// (javaPlatformInterfaces): it has no record to carry one.
		for _, implemented := range javaInterfacesOf(owner) {
			if implemented.Name != name {
				continue
			}
			// **The entry carries one of two things and the value says
			// which.** A slot is a position in the class's own dispatch table
			// and is smaller than that table; anything larger is the first of
			// the run of method addresses the entry itself holds, and then the
			// entry is already what the call site wants to read from.
			if implemented.Slot < class.Slots && class.VTable != 0 {
				if client.logger != nil {
					client.logger.Debug("LGT java interface table resolved",
						"class", class.Name, "interface", name, "slot", implemented.Slot)
				}
				return class.VTable + implemented.Slot*4, nil
			}
			if implemented.Entry == 0 {
				return 0, fmt.Errorf("%s implements %s at slot %d of a %d-slot table",
					class.Name, name, implemented.Slot, class.Slots)
			}
			if client.logger != nil {
				client.logger.Debug("LGT java interface table resolved",
					"class", class.Name, "interface", name, "entry", implemented.Entry)
			}
			return implemented.Entry, nil
		}
	}
	return 0, fmt.Errorf("%s does not name %s among the interfaces it implements", class.Name, name)
}

// park reports the thread as still running and blocks until the session grants
// the next slice. A closed grant channel aborts the run.
func (worker *javaWorker) park() error {
	worker.events <- javaWorkerEvent{}
	if _, ok := <-worker.grant; !ok {
		return errJavaThreadsStopped
	}
	return nil
}

// ServiceJavaThreads grants one slice to every live guest thread whose wait has
// passed, and reports how many ran. It is the other half of a Java title's
// tick: `PaintJava` draws what the threads have done.
func (client *Client) ServiceJavaThreads(ctx context.Context) (int, error) {
	if client.javaRun == nil {
		return 0, nil
	}
	// A timer task that has come due starts first, so its run has a slice in
	// this round; see java_timer.go.
	if err := client.startDueJavaTimerTasks(); err != nil {
		return 0, err
	}
	if len(client.javaRun.workers) == 0 {
		return 0, nil
	}
	runtime := client.javaRun
	now := client.clock.now()
	serviced := 0
	// A running worker may append children. Keep the shared list intact until
	// every original worker has had its turn, then retain all live workers,
	// including children that will receive their first slice next round.
	defer func() {
		live := runtime.workers[:0]
		for _, worker := range runtime.workers {
			if !worker.done {
				live = append(live, worker)
			}
		}
		clear(runtime.workers[len(live):])
		runtime.workers = live
	}()
	for _, worker := range runtime.workers {
		if worker.done || now < worker.wakeAt {
			continue
		}
		event, err := client.grantJavaSlice(ctx, worker)
		if err != nil {
			return serviced, err
		}
		serviced++
		if event.done && event.err != nil && !errors.Is(event.err, ErrGuestExited) {
			return serviced, event.err
		}
	}
	return serviced, nil
}

// nextJavaThreadDue is the wait until the earliest sleeping guest thread is
// eligible again, on the guest's own clock. It is what a Java title has
// instead of a timer, and the tick span needs it for the same reason it needs
// `nextTimerDue`: **a title's frame loop here is a thread that sleeps at the
// end of every frame**, so the interval it sleeps for is the rate it wants,
// and a tick that always stands for the session tick rounds that interval up
// to a multiple of itself.
//
// The rounding is not the whole of the interval, which is what made it hard to
// see. One local title sleeps 100ms against a 50ms tick, which divides
// exactly — but it asks for the sleep *after* doing a frame's work, and the
// work clock has already carried `now` a few milliseconds past the tick
// boundary. The deadline lands at 103ms, the tick after next is only at 100,
// and the frame waits a whole further tick: **150ms of guest time for a frame
// it wanted at 103.** The heavier the frame, the further past the boundary it
// starts, which is why the symptom is "it lags when I move" — moving is the
// frame with the most work in it, and nothing in the host's own cost changes
// at all.
//
// A thread that is already eligible is not a deadline and is skipped: zero
// means "spent its budget", and letting that shorten the tick to nothing would
// stop the guest clock for a thread that never sleeps.
func (client *Client) nextJavaThreadDue() (time.Duration, bool) {
	if client.javaRun == nil {
		return 0, false
	}
	now := client.clock.now()
	earliest, found := time.Duration(0), false
	for _, worker := range client.javaRun.workers {
		// Zero is "spent its budget", not a deadline. It is the case that has
		// to be skipped rather than the one that has already come due: a
		// thread whose deadline has passed **is** the reason to make this tick
		// stand for no time — otherwise the tick advances the clock a whole
		// session tick before handing over the slice, and every wait comes out
		// one tick long. That is a 100ms sleep taking 150ms, every frame.
		if worker.done || worker.wakeAt == 0 {
			continue
		}
		wait := worker.wakeAt - now
		if wait < 0 {
			wait = 0
		}
		if !found || wait < earliest {
			earliest, found = wait, true
		}
	}
	// A timer task is a deadline the same way: the tick lands on it rather than
	// a tick past it. See java_timer.go.
	if wait, due := client.nextJavaTimerDue(now); due && (!found || wait < earliest) {
		earliest, found = wait, true
	}
	return earliest, found
}

// grantJavaSlice hands one thread its slice and waits out the whole of it. The
// session goroutine is blocked here for as long as the guest runs, which is
// what keeps one guest at a time inside the runtime.
func (client *Client) grantJavaSlice(
	ctx context.Context, worker *javaWorker,
) (javaWorkerEvent, error) {
	if client.javaThreadsStopped {
		return javaWorkerEvent{}, errJavaThreadsStopped
	}
	// **A thread that has ended is never granted another slice.** Its goroutine
	// is gone, so the send below would block for ever and take the session with
	// it — a hang with no error and no last frame, which is the worst failure
	// this package can produce. The end is recorded here rather than left to
	// the caller because there are three callers and one of them is a monitor
	// wait, where the thread that ends is not the one the caller was looking
	// at: a title whose `run` threw while holding a lock deadlocked the whole
	// session on the next tick that way.
	if worker.done {
		return javaWorkerEvent{done: true}, nil
	}
	previous := client.activeJavaWorker
	previousTry, previousBuffers, previousDepth := client.javaTry, client.javaTryBuffers, client.javaCallDepth
	client.activeJavaWorker = worker
	client.javaTry, client.javaTryBuffers, client.javaCallDepth = worker.tryFrames, worker.tryBuffers, worker.callDepth
	defer func() {
		worker.tryFrames, worker.tryBuffers, worker.callDepth = client.javaTry, client.javaTryBuffers, client.javaCallDepth
		client.javaTry, client.javaTryBuffers, client.javaCallDepth = previousTry, previousBuffers, previousDepth
		client.activeJavaWorker = previous
	}()
	// The deadline is spent the moment the slice is granted. Leaving it set
	// would make `nextJavaThreadDue` keep reporting a wait that has already
	// been served, and a tick would then stand for no time at all for as long
	// as the thread went without sleeping again — the guest clock would stop.
	// A thread sets it again from inside the slice if it sleeps.
	worker.wakeAt = 0
	if client.logger != nil {
		client.logger.Debug("LGT java slice granted", "worker", fmt.Sprintf("%p", worker),
			"workers", len(client.javaRun.workers))
	}
	owner := client.thread
	if previous != nil {
		owner = previous.armThread
	}
	event := armcore.GrantWorker(owner, worker.armThread, worker.grant, ctx, worker.events)
	if event.done {
		worker.done = true
	}
	return event, nil
}

// StopJavaThreads aborts every guest thread; parked ones wake, fail their run
// and exit. A Host calls it when it tears the session down, and a load calls
// it on the session it replaces.
//
// **They are ended one at a time, and each is waited for.** A thread unwinds
// through this client's own bookkeeping on its way out — the pins its platform
// call took, its call depth, the locks it held — and waking all of them at
// once had two of them doing that together, and the caller carrying on beside
// them into a flush and a destroy. Taking them in turn costs nothing, because
// an unwinding thread runs no guest code, and it means the client is quiet by
// the time this returns.
func (client *Client) StopJavaThreads() {
	if client == nil || client.javaRun == nil || client.javaThreadsStopped {
		return
	}
	client.javaThreadsStopped = true
	for _, worker := range client.javaRun.workers {
		if worker.done {
			continue
		}
		// A thread parked inside its own call answers with a last event when
		// its run ends. One that has not been granted a slice yet — started,
		// or restored, and still waiting for its first — returns without one.
		parked := worker.restored == nil && worker.armThread != nil && len(worker.armThread.LiveContexts()) > 1
		close(worker.grant)
		if parked {
			<-worker.events
		}
		worker.done = true
	}
	client.javaRun.workers = nil
}

// Monitors: `synchronized`, which the compiler turns into a pair of calls
// around the body of a method and a third on the path that rethrows.
//
// A synchronized method compiles to `setjmp; if (exception) { exit; rethrow }
// enter; body; leave the try region; exit`, so **the two slots are told apart
// by where they sit**: one runs where the protected body begins and the other
// where it ends and again where an exception leaves it. That is monitorenter
// and monitorexit, and it is the only reading under which the exception path
// makes sense — a handler that runs the *entry* on its way out would leave the
// lock held forever.
//
// Threads here run one at a time, so a lock is only ever contended across a
// park: a thread that spends its slice inside a synchronized body, or sleeps
// there. The first case is taken away — a thread holding a monitor is granted
// another window instead of being parked — and what is left is handled by
// letting the owner run until it lets go.
const (
	// maxJavaMonitorWaits bounds how long a contended enter waits before it is
	// reported. A wait this long is a deadlock, not a delay.
	maxJavaMonitorWaits = 4096
	// maxJavaSliceRenewals bounds how many windows a thread holding a monitor
	// may take before it is parked anyway, so a loop inside a synchronized
	// body cannot hold the frame for ever.
	maxJavaSliceRenewals = 64
)

// javaMonitor is one object's lock: who holds it and how many times, because
// the language lets a thread re-enter one it already owns.
type javaMonitor struct {
	owner *javaWorker
	count int
	// held marks that the platform's own thread is the owner, which is not a
	// worker and so cannot be told apart by the pointer alone.
	platform bool
}

// javaMonitorEnter takes an object's lock for whoever is running.
func (client *Client) javaMonitorEnter(ctx context.Context, object uint32) error {
	runtime := client.javaRuntimeState()
	for wait := 0; wait < maxJavaMonitorWaits; wait++ {
		monitor := runtime.monitors[object]
		worker := client.activeJavaWorker
		switch {
		case monitor == nil || monitor.count == 0:
			runtime.monitors[object] = &javaMonitor{owner: worker, count: 1, platform: worker == nil}
			client.holdJavaMonitor(worker, 1)
			return nil
		case monitor.owner == worker && monitor.platform == (worker == nil):
			monitor.count++
			client.holdJavaMonitor(worker, 1)
			return nil
		case worker != nil:
			// Another thread has it. Park and look again: the owner runs on
			// some later slice and lets go there.
			worker.wakeAt = 0
			if err := worker.park(); err != nil {
				return err
			}
		case monitor.owner != nil:
			// The platform's own thread wants a lock a guest thread holds,
			// which means that thread parked inside the body. Nothing else can
			// run it, so it is run from here until it lets go — the wait a
			// handset's own scheduler would have made.
			if _, err := client.grantJavaSlice(ctx, monitor.owner); err != nil {
				return err
			}
		default:
			return fmt.Errorf("the monitor of %#x is held by nothing", object)
		}
	}
	return fmt.Errorf("the monitor of %#x could not be taken", object)
}

// javaMonitorExit gives one level of an object's lock back.
func (client *Client) javaMonitorExit(object uint32) error {
	runtime := client.javaRuntimeState()
	monitor := runtime.monitors[object]
	if monitor == nil || monitor.count == 0 {
		return fmt.Errorf("the monitor of %#x was left without being taken", object)
	}
	monitor.count--
	client.holdJavaMonitor(monitor.owner, -1)
	if monitor.count == 0 {
		delete(runtime.monitors, object)
	}
	return nil
}

// holdJavaMonitor counts the locks one runner holds, which is what says whether
// it may be parked at the end of its window.
func (client *Client) holdJavaMonitor(worker *javaWorker, delta int) {
	if worker == nil {
		return
	}
	worker.monitors += delta
}

// releaseJavaMonitors gives back every lock a finished thread still held. A
// thread that failed inside a synchronized body would otherwise leave it shut.
func (client *Client) releaseJavaMonitors(worker *javaWorker) {
	if client.javaRun == nil {
		return
	}
	for object, monitor := range client.javaRun.monitors {
		if monitor.owner == worker && !monitor.platform {
			delete(client.javaRun.monitors, object)
		}
	}
	worker.monitors = 0
}

// javaThreadIsAlive is `Thread.isAlive()`, vtable slot 13: whether the thread
// has been started and has not finished. A title's paint asks it every frame
// while a loader thread builds what the paint is about to draw, and reads the
// answer as "is what I am about to touch there yet".
//
// **A thread nothing started is not alive, and neither is one whose worker is
// done.** Answering true for the second leaves a title waiting on a load that
// already finished; answering false for a thread that is still loading sends
// the paint into the objects the loader has not made yet, which is a
// NullPointerException in the title's own code with nothing here to blame.
//
// The slot number is the declaration rule — `java/lang/Thread`'s own virtual
// methods from 10 are `start`, `run`, `interrupt`, `isAlive`, `setPriority`,
// which lands `start` on 10 and `setPriority` on 14, the two this table already
// had from their own call sites. The call site agrees independently: it takes
// the receiver alone, and answering it 0 and 1 sends a title down two different
// paths, so the answer is a boolean rather than a dropped one.
func javaThreadIsAlive(
	client *Client, _ context.Context, _ *armcore.Thread, arguments []uint32,
) (uint32, error) {
	thread, known := client.javaRuntimeState().threads[arguments[0]]
	if !known || thread.worker == nil || thread.worker.done {
		return javaFalse, nil
	}
	return javaTrue, nil
}

// javaThreadJoin is `Thread.join()`, vtable slot 17: wait until the thread has
// ended. The slot is the declaration rule's — Thread's own run from 10 is
// start, run, interrupt, isAlive, setPriority, getPriority, getName, join, the
// order of the specification's class page, which the anchors at 10, 13 and 14
// already sit on.
//
// **A guest thread that joins hands its turn over until the other is done**, a
// slice at a time, the way a wait does: nothing here queues a thread to be
// woken, so it looks again each time its turn comes, and a thread that joins
// itself waits for ever, as the language says it does. The platform's own
// thread has no slice to end, so it gives the other threads their slices
// itself until the one it waits for is done — bounded, because a thread that
// never ends would otherwise hold the session's own call for good.
//
// **An interrupt ends the join with InterruptedException**, as it does in the
// KTF and SKT runtimes (internal/jvm): one already pending throws at once, and
// one that arrives while the thread waits throws when its turn comes. A join
// on a thread that is not running returns before the interrupt is looked at,
// which is the class library's order, and leaves it pending.
func javaThreadJoin(
	client *Client, ctx context.Context, thread *armcore.Thread, arguments []uint32,
) (uint32, error) {
	if !client.javaThreadAlive(arguments[0]) {
		return 0, nil
	}
	if client.takeJavaInterrupt() {
		return 0, client.throwJavaInterrupted(thread, "join")
	}
	err := client.awaitJavaThread(ctx, client.activeJavaWorker, arguments[0], true)
	if errors.Is(err, errJavaJoinInterrupted) {
		client.takeJavaInterrupt()
		return 0, client.throwJavaInterrupted(thread, "join")
	}
	return 0, err
}

// errJavaJoinInterrupted is a live join an interrupt ended; javaThreadJoin
// throws it to the title.
var errJavaJoinInterrupted = errors.New("the join was interrupted")

// javaThreadAlive reports whether a Thread object's thread is started and has
// not ended.
func (client *Client) javaThreadAlive(object uint32) bool {
	target, known := client.javaRuntimeState().threads[object]
	return known && target.worker != nil && !target.worker.done
}

// maxJavaJoinRounds is how many rounds of every guest thread the platform's
// own thread gives one it joins before the join is reported. A round can be a
// whole slice of every thread (javaThreadSliceSteps), and the session's tick
// is held for all of them, so the bound is what a thread that never ends
// costs: about four billion steps, where a thread told to stop ends in one
// or two rounds and one loading a level in tens.
const maxJavaJoinRounds = 1 << 10

// joinJavaThread is the waiting itself. It is separate because a restored
// thread runs it again from the top: what a join had left when the checkpoint
// was taken is all of it. See checkpoint_worker.go.
//
// **A restored join is not cut short by an interrupt**: it waits until the
// thread has ended, and the interrupt stays pending for the next sleep, wait or
// join to throw. The remainder it completes has no exception to throw into, and
// returning early would tell the title a thread had ended that has not.
func (client *Client) joinJavaThread(ctx context.Context, worker *javaWorker, object uint32) error {
	return client.awaitJavaThread(ctx, worker, object, false)
}

// awaitJavaThread waits until a thread has ended. An interruptible wait also
// ends, with errJavaJoinInterrupted, once the waiting thread is interrupted.
func (client *Client) awaitJavaThread(ctx context.Context, worker *javaWorker, object uint32, interruptible bool) error {
	alive := func() bool { return client.javaThreadAlive(object) }
	interrupted := func() bool { return interruptible && client.javaInterruptPending() }
	if worker != nil {
		for alive() {
			if interrupted() {
				return errJavaJoinInterrupted
			}
			worker.wakeAt, worker.yields = 0, 0
			if err := worker.park(); err != nil {
				return err
			}
		}
		return nil
	}
	for rounds := 0; alive(); rounds++ {
		if interrupted() {
			return errJavaJoinInterrupted
		}
		if rounds >= maxJavaJoinRounds {
			return fmt.Errorf("join on a thread that has not ended after %d rounds of every thread", rounds)
		}
		// A thread asleep is charged its sleep, the way a wait the platform's
		// thread cannot park against is charged to the guest clock.
		if wait := client.javaRuntimeState().threads[object].worker.wakeAt - client.clock.now(); wait > 0 {
			_ = client.clock.advance(wait)
		}
		if err := client.runOtherJavaWorkers(ctx); err != nil {
			return err
		}
	}
	return nil
}

// javaThreadSetPriority is `Thread.setPriority(int)`. The specification gives
// it no return and no failure, and there is nothing here for it to change: a
// guest thread on this platform is scheduled by the slice the session grants
// it, not by a number the title picks, so every thread runs at the same rate
// whatever it asks for. The value is kept against the thread all the same,
// because a title that sets a priority is entitled to read the same one back.
func javaThreadSetPriority(
	client *Client, _ context.Context, _ *armcore.Thread, arguments []uint32,
) (uint32, error) {
	thread, known := client.javaRuntimeState().threads[arguments[0]]
	if !known {
		return 0, fmt.Errorf("the object at %#x is not a thread this platform issued", arguments[0])
	}
	thread.priority = int32(arguments[1])
	return 0, nil
}

// javaObjectWait is `Object.wait()`, slot 9: give the object's lock back, let
// something else run, and take the lock again before returning.
//
// **Nothing here holds a wait queue**, and the language does not require one:
// a wait may return without having been notified, and every correct caller
// tests its condition again in a loop. So this is one turn handed over rather
// than a sleep with a wake-up — which is also the only thing that can work
// beside a `notify` with no queue to move anything out of (java_api.go).
//
// What it must do is let go of the lock. A wait that kept it would stop the
// very thread that is meant to change the condition from entering the body
// that changes it, and the two would sit there for the rest of the session.
// The whole depth goes back and the same depth is retaken, because a
// `synchronized` method calling another one on the same object waits from
// inside two.
func javaObjectWait(
	client *Client, ctx context.Context, thread *armcore.Thread, arguments []uint32,
) (uint32, error) {
	answer, err := client.waitOnJavaObject(ctx, arguments[0], 0)
	return client.javaWaitAnswer(thread, answer, err)
}

// javaObjectWaitTimed is `Object.wait(long)`, slot 7: the same handover, with a
// deadline. **The deadline is the whole of the difference here.** Without a
// queue to be woken from, a wait that names a timeout is a wait that ends when
// the timeout does — which is exactly what a title polling a condition every
// forty milliseconds asked for, and the only reading under which it does not
// spin. The long arrives in two words, low first, like every other on this
// platform.
func javaObjectWaitTimed(
	client *Client, ctx context.Context, thread *armcore.Thread, arguments []uint32,
) (uint32, error) {
	milliseconds := uint64(arguments[1]) | uint64(arguments[2])<<32
	if milliseconds > uint64(time.Hour/time.Millisecond) {
		return 0, fmt.Errorf("a wait of %d milliseconds", milliseconds)
	}
	answer, err := client.waitOnJavaObject(ctx, arguments[0], time.Duration(milliseconds)*time.Millisecond)
	return client.javaWaitAnswer(thread, answer, err)
}

// javaObjectWaitNanosInterruptible is `Object.wait(long, int)`, slot 8: the
// form java_object.go reads, answered the way the other two wait forms are
// when an interrupt ends it.
func javaObjectWaitNanosInterruptible(
	client *Client, ctx context.Context, thread *armcore.Thread, arguments []uint32,
) (uint32, error) {
	answer, err := javaObjectWaitNanos(client, ctx, thread, arguments)
	return client.javaWaitAnswer(thread, answer, err)
}

// errJavaWaitInterrupted is a wait an interrupt ended, with the lock taken
// back: javaWaitAnswer throws it to the title.
var errJavaWaitInterrupted = errors.New("the wait was interrupted")

// javaWaitAnswer turns a wait an interrupt ended into the InterruptedException
// it throws, and leaves every other answer alone.
func (client *Client) javaWaitAnswer(thread *armcore.Thread, answer uint32, err error) (uint32, error) {
	if errors.Is(err, errJavaWaitInterrupted) {
		return 0, client.throwJavaInterrupted(thread, "wait")
	}
	return answer, err
}

// waitOnJavaObject is the wait every form shares. **An interrupt ends it with
// errJavaWaitInterrupted**, as the KTF and SKT runtimes end theirs with
// InterruptedException: one already pending before the lock is given up, which
// then stays held, and one that arrives during the wait once the lock has been
// taken back at its depth. The ownership check comes first, as theirs does.
func (client *Client) waitOnJavaObject(
	ctx context.Context, object uint32, timeout time.Duration,
) (uint32, error) {
	runtime := client.javaRuntimeState()
	worker := client.activeJavaWorker
	monitor := runtime.monitors[object]
	if monitor == nil || monitor.count == 0 ||
		monitor.owner != worker || monitor.platform != (worker == nil) {
		return 0, fmt.Errorf("wait on %#x, whose lock the waiting thread does not hold", object)
	}
	if client.takeJavaInterrupt() {
		return 0, errJavaWaitInterrupted
	}
	depth := monitor.count
	delete(runtime.monitors, object)
	client.holdJavaMonitor(worker, -depth)
	if worker != nil {
		worker.wakeAt, worker.yields = 0, 0
		if timeout > 0 {
			worker.wakeAt = client.clock.now() + timeout
		}
		worker.waiting = javaWaitRecord{active: true, object: object, depth: depth}
		defer func() { worker.waiting = javaWaitRecord{} }()
		if err := worker.park(); err != nil {
			return 0, err
		}
	} else {
		// The platform's own thread has no slice of its own to end, so the
		// turn it hands over has to be taken here; a deadline it cannot park
		// against is charged to the guest clock the way `sleep` charges one.
		if timeout > 0 {
			_ = client.clock.advance(timeout)
		}
		if err := client.runOtherJavaWorkers(ctx); err != nil {
			return 0, err
		}
	}
	if err := client.finishJavaWait(ctx, worker, object, depth); err != nil {
		return 0, err
	}
	if client.takeJavaInterrupt() {
		return 0, errJavaWaitInterrupted
	}
	return 0, nil
}

// finishJavaWait is the half of a wait that runs once the turn comes back:
// take the lock again, at the depth it was given up from. It is separate
// because a restored thread runs only this half — its park was taken before
// the checkpoint and the half above it is not run twice. See
// checkpoint_worker.go.
func (client *Client) finishJavaWait(
	ctx context.Context, worker *javaWorker, object uint32, depth int,
) error {
	if err := client.javaMonitorEnter(ctx, object); err != nil {
		return err
	}
	if retaken := client.javaRuntimeState().monitors[object]; retaken != nil {
		retaken.count = depth
		client.holdJavaMonitor(worker, depth-1)
	}
	return nil
}

// runOtherJavaWorkers gives each live guest thread one slice. It is what the
// platform's own thread does instead of parking: it has no slice of its own to
// end, so the turn it hands over has to be taken here and now.
func (client *Client) runOtherJavaWorkers(ctx context.Context) error {
	if client.javaRun == nil {
		return nil
	}
	// The turn includes a timer task that has come due, which is what a wait
	// on the platform's own thread for a task's work is waiting for.
	if err := client.startDueJavaTimerTasks(); err != nil {
		return err
	}
	for _, worker := range append([]*javaWorker(nil), client.javaRun.workers...) {
		if worker.done {
			continue
		}
		event, err := client.grantJavaSlice(ctx, worker)
		if err != nil {
			return err
		}
		if !event.done {
			continue
		}
		worker.done = true
		if event.err != nil && !errors.Is(event.err, ErrGuestExited) {
			return event.err
		}
	}
	return nil
}
