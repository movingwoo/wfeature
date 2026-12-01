package jvm

import (
	"errors"
	"sync"
)

// YieldObservation reads the state on which a platform-certified idle loop
// depends. A predicate must make every mutable input part of this observation.
type YieldObservation struct {
	signal *yieldSignal
}

type yieldSignal struct {
	once sync.Once
	done chan struct{}
}

func (s *yieldSignal) wake() {
	if s != nil {
		s.once.Do(func() { close(s.done) })
	}
}

// All waiters in one VM can recheck on the same wake. If a host shares an
// object between VMs, release its previous subscribers before replacing them.
// The caller holds the lock that protects both the value and its subscription.
func (s *yieldSignal) subscribe(slot **yieldSignal) {
	if *slot != s {
		(*slot).wake()
		*slot = s
	}
}

// Field reads the same fully qualified field and presence bit as FieldValue.
func (read *YieldObservation) Field(object *Object, key string) (Value, bool) {
	if object == nil || read.signal == nil {
		return object.FieldValue(key)
	}
	object.fieldMu.Lock()
	defer object.fieldMu.Unlock()
	read.signal.subscribe(&object.yieldSignal)
	value, ok := object.Fields[key]
	return value, ok
}

var errExternalYieldArray = errors.New("yield observation requires in-heap array storage")

// Element reads an in-heap array slot. Externally backed storage can change
// outside the JVM's store boundary and cannot support this observation.
func (read *YieldObservation) Element(array *Array, index int) (Value, error) {
	if read.signal == nil {
		array.mu.RLock()
		defer array.mu.RUnlock()
	} else {
		array.mu.Lock()
		defer array.mu.Unlock()
		read.signal.subscribe(&array.yieldSignal)
	}
	if _, ok := array.storage.(valueStorage); !ok {
		return VoidValue(), errExternalYieldArray
	}
	if !array.inRange(index, 1) {
		return VoidValue(), array.indexError(index)
	}
	return array.storage.Load(index)
}

func (vm *VM) yieldNotifications() (*yieldSignal, <-chan struct{}) {
	vm.threadMu.Lock()
	defer vm.threadMu.Unlock()
	if vm.yieldSignal != nil {
		select {
		case <-vm.yieldSignal.done:
		default:
			return vm.yieldSignal, vm.checkpointWake
		}
	}
	vm.yieldSignal = &yieldSignal{done: make(chan struct{})}
	return vm.yieldSignal, vm.checkpointWake
}

func (vm *VM) wakeIdleYields() {
	vm.threadMu.Lock()
	vm.yieldSignal.wake()
	vm.threadMu.Unlock()
}

var peekYield YieldObservation

func (vm *VM) waitAtIdleYield(state *execution) error {
	f := state.topFrame
	if state.thread == nil || f == nil || f.parent != nil || f.method.Name != "run" ||
		f.method.Descriptor != "()V" || f.method.AccessFlags&0x28 != 0 || len(f.locals) == 0 ||
		f.nativeDepth != f.threadRuns || state.nativeDepth != state.threadRuns+1 {
		return nil
	}
	self := f.locals[0].ref
	if self == nil || self.ClassName != f.class.Name || vm.watchingStores() ||
		!vm.config.WorkerIdle(&peekYield, self, f.opcodePC) {
		return nil
	}

	// An input can arrive between recognizing the loop and arming its wait.
	// Read every dependency again while subscribing under the writer's lock.
	signal, checkpoint := vm.yieldNotifications()
	if !vm.config.WorkerIdle(&YieldObservation{signal: signal}, self, f.opcodePC) || vm.watchingStores() {
		return nil
	}
	select {
	case <-signal.done:
	case <-checkpoint:
		// Return from the native so the next bytecode boundary can be captured.
	case <-vm.closed:
		return ErrClosed
	}
	return nil
}
