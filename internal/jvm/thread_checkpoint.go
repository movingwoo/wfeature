package jvm

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

type bytecodeThreadWait struct {
	kind                                  string
	remaining                             time.Duration
	object                                *Object
	depth                                 int
	timed, notified, reenter, interrupted bool
	notification                          chan struct{}
	arguments                             []Value // Borrowed only while waiting to enter a native monitor.
}

// ParkedThreads owns a barrier across every JVM-owned guest thread. Host
// invocations and platform producers must already be excluded by the caller.
// Every successful PauseThreads must be paired with Resume, including when
// subsequent capture or detached preparation is refused.
type ParkedThreads struct {
	vm       *VM
	barrier  *threadBarrier
	once     sync.Once
	released atomic.Bool
	threads  []*Object
	calls    []*execution
}

// Host suspension and a checkpoint can hold the same workers. Both holds
// must end before workers resume. The VM's threadMu protects holds and parked.
type threadBarrier struct {
	holds   int
	parked  map[*execution]bool
	changed chan struct{}
	resume  chan struct{}
}

func (vm *VM) holdThreadBarrier() *threadBarrier {
	vm.threadMu.Lock()
	defer vm.threadMu.Unlock()
	barrier := vm.checkpointPause.Load()
	if barrier == nil {
		barrier = &threadBarrier{parked: make(map[*execution]bool), changed: make(chan struct{}, 1), resume: make(chan struct{})}
		vm.checkpointPause.Store(barrier)
		close(vm.checkpointWake)
	}
	barrier.holds++
	return barrier
}

func (vm *VM) releaseThreadBarrier(barrier *threadBarrier) {
	vm.threadMu.Lock()
	defer vm.threadMu.Unlock()
	barrier.holds--
	if barrier.holds == 0 {
		vm.checkpointWake = make(chan struct{})
		vm.checkpointPause.Store(nil)
		close(barrier.resume)
	}
}

// SuspendThreads allows current workers up to grace to finish, then asks
// remaining JVM-owned workers to stop at their next bytecode or wait boundary.
// A worker inside a native call joins the barrier when it returns. Call the
// result to resume.
func (vm *VM) SuspendThreads(grace time.Duration) func() {
	if vm.config.GuestThreadStarter != nil {
		return func() {}
	}
	if grace > 0 {
		_ = vm.WaitForWorkers(grace)
	}
	barrier := vm.holdThreadBarrier()
	return sync.OnceFunc(func() { vm.releaseThreadBarrier(barrier) })
}

// WaitForWorkers waits until every JVM-owned worker has finished, including
// children started by an exiting worker. The caller excludes new host starts.
func (vm *VM) WaitForWorkers(limit time.Duration) error {
	if vm.config.GuestThreadStarter != nil {
		return nil
	}
	done := vm.nextRunningWorker()
	if done == nil {
		return nil
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	for done != nil {
		select {
		case <-done:
			done = vm.nextRunningWorker()
		case <-timer.C:
			return context.DeadlineExceeded
		case <-vm.closed:
			return ErrClosed
		}
	}
	return nil
}

func (vm *VM) nextRunningWorker() <-chan struct{} {
	vm.threadMu.Lock()
	defer vm.threadMu.Unlock()
	for _, worker := range vm.threads {
		select {
		case <-worker.done: // A completed run may still be unregistering itself.
		default:
			return worker.done
		}
	}
	return nil
}

// PauseThreads stops running bytecode at instruction boundaries and wakes
// sleeping threads into the same barrier. It runs no lifecycle callback.
// Unsupported native calls may not reach a boundary; cancellation releases
// the checkpoint hold and leaves any Host suspension in place.
func (vm *VM) PauseThreads(ctx context.Context) (*ParkedThreads, error) {
	if vm == nil || vm.config.GuestThreadStarter != nil {
		return nil, fmt.Errorf("JVM checkpoint barrier requires JVM-owned threads")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !vm.checkpointMu.TryLock() {
		return nil, fmt.Errorf("JVM checkpoint barrier is already held")
	}
	barrier := vm.holdThreadBarrier()
	paused := &ParkedThreads{vm: vm, barrier: barrier}
	for {
		vm.threadMu.Lock()
		ready := true
		for _, thread := range vm.threads {
			if thread.execution == nil || !barrier.parked[thread.execution] {
				ready = false
				break
			}
		}
		if ready {
			for thread, state := range vm.threads {
				paused.threads = append(paused.threads, thread)
				paused.calls = append(paused.calls, state.execution)
			}
			slices.SortFunc(paused.calls, func(a, b *execution) int {
				if a.id < b.id {
					return -1
				}
				if a.id > b.id {
					return 1
				}
				return 0
			})
		}
		vm.threadMu.Unlock()
		select {
		case <-ctx.Done():
			paused.Resume()
			return nil, ctx.Err()
		case <-vm.closed:
			paused.Resume()
			return nil, ErrClosed
		default:
		}
		if ready {
			return paused, nil
		}
		select {
		case <-barrier.changed:
		case <-ctx.Done():
			paused.Resume()
			return nil, ctx.Err()
		case <-vm.closed:
			paused.Resume()
			return nil, ErrClosed
		}
	}
}

// Resume releases the barrier exactly once. Relative sleeps exclude the time
// spent parked, so encoding a record does not consume their remaining delay.
func (paused *ParkedThreads) Resume() {
	if paused == nil {
		return
	}
	paused.once.Do(func() {
		paused.released.Store(true)
		paused.vm.releaseThreadBarrier(paused.barrier)
		paused.vm.checkpointMu.Unlock()
	})
}

func (vm *VM) notifyThreadCheckpoint() {
	if paused := vm.checkpointPause.Load(); paused != nil {
		select {
		case paused.changed <- struct{}{}:
		default:
		}
	}
}

func (vm *VM) parkThread(state *execution) error {
	if state == nil || state.thread == nil {
		return nil
	}
	for paused := vm.checkpointPause.Load(); paused != nil; paused = vm.checkpointPause.Load() {
		vm.threadMu.Lock()
		paused.parked[state] = true
		vm.threadMu.Unlock()
		vm.notifyThreadCheckpoint()
		select {
		case <-paused.resume:
		case <-vm.closed:
			return ErrClosed
		}
	}
	select {
	case <-vm.closed:
		return ErrClosed
	default:
		return nil
	}
}

// sleepCheckpointThread throws for an interrupt that came before the sleep.
// Consuming it takes the wake token interrupt posted as well as the flag, or
// the next sleep or wait would find the token and throw for it a second time.
func (vm *VM) sleepCheckpointThread(execution *execution, duration time.Duration) error {
	if vm.consumeThreadInterrupt(execution.thread) {
		return guestException("java/lang/InterruptedException", "thread interrupted")
	}
	return vm.waitCheckpointSleep(execution, duration)
}

// A restored sleep resumes after its initial interruption check. A pending
// interrupt therefore follows the same channel branch as in the source.
func (vm *VM) waitCheckpointSleep(execution *execution, duration time.Duration) error {
	state := vm.threadState(execution.thread)
	wait := &bytecodeThreadWait{kind: "sleep", remaining: duration}
	execution.wait = wait
	defer func() { execution.wait = nil }()
	for {
		vm.threadMu.Lock()
		wake := vm.checkpointWake
		vm.threadMu.Unlock()
		if vm.checkpointPause.Load() != nil {
			if err := vm.parkThread(execution); err != nil {
				return err
			}
			continue
		}
		deadline := time.Now().Add(wait.remaining)
		timer := time.NewTimer(wait.remaining)
		select {
		case <-timer.C:
			return nil
		case <-vm.closed:
			timer.Stop()
			return ErrClosed
		case <-state.wake:
			timer.Stop()
			state.mu.Lock()
			state.interrupted = false
			state.mu.Unlock()
			return guestException("java/lang/InterruptedException", "thread interrupted")
		case <-wake:
			timer.Stop()
			wait.remaining = max(deadline.Sub(time.Now()), 0)
			if err := vm.parkThread(execution); err != nil {
				return err
			}
		}
	}
}
