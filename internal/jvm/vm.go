package jvm

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/movingwoo/wfeature/internal/jvm/classfile"
)

var (
	ErrStepLimit  = errors.New("JVM instruction limit exceeded")
	ErrFrameLimit = errors.New("JVM frame limit exceeded")
)

// NativeMethod is a method body written in Go.
//
// **The arguments are borrowed for the length of the call.** The interpreter
// pops them into a slice it takes from the execution and gives back when the
// call returns, so a body that keeps the slice would be reading a later call's
// arguments. Keep the values, not the slice; every native in this repository
// already does, which is what made the borrow possible. The slice is emptied
// when it is given back, so a body that breaks this reads zero values and fails
// on its own argument check rather than quietly answering with someone else's.
type NativeMethod func(vm *VM, arguments []Value) (Value, error)

// ContextAOTInvoker executes a platform-owned AOT method when interpreted bytecode
// dispatches into a class that exists only as registered AOT metadata. The
// receiver is the first argument for instance methods.
type ContextAOTInvoker func(call *Invocation, className, name, descriptor string, arguments []Value) (Value, error)

// SetContextAOTInvoker preserves execution ownership across a platform round trip.
func (vm *VM) SetContextAOTInvoker(invoker ContextAOTInvoker) {
	vm.mu.Lock()
	vm.contextAOTInvoker = invoker
	vm.aotInvoker = nil
	vm.mu.Unlock()
}

// AOTConstructor makes an object of a class that exists only as registered AOT
// metadata and runs that class's own no-argument constructor, on the execution
// of the call that asked. Class.newInstance has already refused what CLDC
// refuses — an abstract class, an interface, a class without its own
// `<init>()V`, a constructor the caller may not reach — before it is called. A
// platform installs one so the object is made the way the platform makes its
// guest's objects; without one the constructor runs through the AOT invoker.
type AOTConstructor func(call *Invocation, class AOTClassMetadata) (*Object, error)

// SetAOTConstructor installs the platform's construction of AOT classes.
func (vm *VM) SetAOTConstructor(constructor AOTConstructor) {
	vm.mu.Lock()
	vm.aotConstructor = constructor
	vm.mu.Unlock()
}

// AOTInvoker bridges AOT methods without preserving an invocation context.
type AOTInvoker func(className, name, descriptor string, arguments []Value) (Value, error)

// SetAOTInvoker installs the platform bridge used when interpreted code calls
// into AOT-only classes.
func (vm *VM) SetAOTInvoker(invoker AOTInvoker) {
	vm.mu.Lock()
	vm.aotInvoker = invoker
	vm.contextAOTInvoker = nil
	vm.mu.Unlock()
}

// invokeAOTFallback delegates a failed bytecode resolution to the platform
// AOT bridge when the lookup class is registered AOT metadata.
func (vm *VM) invokeAOTFallback(state *execution, className, name, descriptor string, arguments []Value) (Value, bool, error) {
	vm.mu.RLock()
	invoker := vm.aotInvoker
	contextual := vm.contextAOTInvoker
	vm.mu.RUnlock()
	if invoker == nil && contextual == nil {
		return VoidValue(), false, nil
	}
	if _, ok := vm.AOTClass(className); !ok {
		return VoidValue(), false, nil
	}
	if contextual != nil {
		result, err := contextual(&Invocation{vm: vm, state: state}, className, name, descriptor, arguments)
		return result, true, err
	}
	result, err := invoker(className, name, descriptor, arguments)
	return result, true, err
}

type Options struct {
	MaxSteps       uint64
	MaxFrames      int
	MaxArrayLength int
	// MaxHeapBytes is the most the guest may keep alive, in the bytes this
	// runtime spends on its objects; past it an allocation raises
	// OutOfMemoryError. Zero is DefaultMaxHeapBytes. See guestHeap.
	MaxHeapBytes int64
	Logger       *slog.Logger
	// TraceInstructions writes one log line per bytecode instruction. It is a
	// tool rather than a log level, and it is off unless a Host asks for it:
	// the line is on the hottest path there is, and a title that runs for a
	// second writes millions of them, which costs more than the emulation and
	// moves every timing the trace was opened to look at. The other execution
	// core has no equivalent at all — its trace is `runlgt -trace N`, bounded
	// by a count — and this is the same bargain.
	TraceInstructions bool
	Clock             func() int64
	// Speed is how fast the guest's time runs against the wall, asked each
	// time a wait is taken so a Host can change it while a game is running.
	// Nil is the speed the game was written for. It scales what a guest wait
	// costs — Thread.sleep, a monitor's timed wait — and a platform that
	// installs it should scale Clock by the same factor, because a game that
	// sleeps on one clock and measures on another measures nonsense.
	Speed       func() float64
	AsyncError  func(error)
	ThreadYield func() error
	// WorkerIdle identifies a monitor-free, clock-independent fixed point of a
	// particular worker's run() at a Thread.yield bytecode offset. The predicate
	// reads every dependency through the observation and has no side effects.
	WorkerIdle func(*YieldObservation, *Object, int) bool
	// ByteDecoder converts platform byte content to text for the String byte
	// constructors and ByteEncoder is its String.getBytes inverse. Platforms
	// with a non-UTF-8 default charset, such as KTF's EUC-KR, install both;
	// the default keeps UTF-8 with replacement characters.
	ByteDecoder func([]byte) string
	ByteEncoder func(string) []byte
	// GuestThreadStarter replaces the goroutine-backed Thread.start. Platforms
	// whose guest threads share one cooperative execution core queue the
	// thread object for their own service loop instead.
	GuestThreadStarter func(thread *Object) error
	// RestartableThreads lets Thread.start run a thread again once its run()
	// has returned. The language refuses a second start with
	// IllegalThreadStateException, and so does this runtime unless a platform
	// selects this for a code revision written for a handset VM that allowed
	// it: one whose startApp starts again, on the same Thread object, the loop
	// its pauseApp ended. The second run starts as a new thread would, not
	// interrupted and with nothing of the first run left; a thread still alive
	// is refused as before. A platform whose GuestThreadStarter keeps its own
	// record of a thread has to expect the same object a second time.
	RestartableThreads bool
	// RenewSteps is asked whether an execution that has spent MaxSteps may have
	// another window. Without it MaxSteps is a ceiling on one execution, which
	// is the right answer for a Host call that should not run away and the
	// wrong one for a game's own thread: that thread is the game, and it spends
	// instructions for as long as the title is running. A platform that installs
	// this makes MaxSteps a window and keeps the stop condition its own — its
	// runtime being torn down — which is the only condition a spinning guest can
	// be stopped by. Returning an error ends the execution with that error.
	RenewSteps func() error
	// Exit is what System.exit(status) does. A MIDlet is not supposed to call
	// it — notifyDestroyed is the lifecycle's own way out — but titles of this
	// era ship it on the path out of an error dialog, and with no hook the
	// call ends the session as a failed method rather than as the shutdown the
	// title asked for. A platform installs the same teardown its destroy path
	// uses.
	Exit func(status int32) error
}

// decodePlatformBytes converts guest byte content to text using the
// platform's default charset when one is installed.
func (vm *VM) decodePlatformBytes(data []byte) string {
	if vm != nil && vm.config.ByteDecoder != nil {
		return vm.config.ByteDecoder(append([]byte(nil), data...))
	}
	return strings.ToValidUTF8(string(data), "�")
}

// encodePlatformString is the String.getBytes inverse of decodePlatformBytes.
func (vm *VM) encodePlatformString(value string) []byte {
	if vm != nil && vm.config.ByteEncoder != nil {
		return vm.config.ByteEncoder(value)
	}
	return []byte(value)
}

type contextNativeMethod func(vm *VM, state *execution, arguments []Value) (Value, error)

// nativeEntry is one registered body. A method has one kind or the other and
// never both, so they share a table: the interpreter asks once per call
// instead of hashing a three-string key twice for an answer that is almost
// always "neither".
type nativeEntry struct {
	plain   NativeMethod
	context contextNativeMethod
}

type methodKey struct {
	class      string
	name       string
	descriptor string
}

type fieldKey struct {
	class      string
	name       string
	descriptor string
}

type VM struct {
	// storeObserver is shown every guest store to a field, a static or an
	// array element. It is an atomic pointer because a Host installs it
	// between ticks while guest threads are the ones that fire it, and it is
	// nil whenever nobody is watching so a title that is not being
	// investigated pays one nil check per store and nothing else.
	storeObserver atomic.Pointer[func(StoreEvent)]

	loader *Loader
	config Options
	// heap is the budget every guest allocation is charged to.
	heap *guestHeap
	// traceInstructions is the answer to "is anyone listening to the per
	// instruction trace", settled once at construction because the logger and
	// its level are settled once too. See Options.TraceInstructions.
	traceInstructions bool
	aotMu             sync.RWMutex

	mu sync.RWMutex
	// natives holds both kinds of registered body in one table. It was two,
	// and the interpreter asked both on every call — two hashes of a
	// three-string key for an answer that is almost always "neither".
	natives map[methodKey]nativeEntry
	// builtinNatives marks the entries of natives that came from the
	// runtime's own implementations. A platform may replace one of those —
	// KTF answers Class.getName from its guest class records — while two
	// platform registrations of the same method stay an error, because that
	// is a mistake rather than an override.
	builtinNatives map[methodKey]bool
	// definedConstants holds the static finals of classes declared in Go,
	// which have no constant pool for the class initializer to read them from.
	definedConstants    map[string][]definedConstant
	statics             map[fieldKey]Value
	internedStrings     map[string]*Object
	internedStringBytes int
	// classObjects holds the one java/lang/Class object each class name has.
	// getClass, a class literal and Class.forName all answer from it, because
	// a title compares classes with == and locks on a class literal.
	classObjects map[string]*Object
	// declaringFields caches field resolution: which class in a reference's
	// chain actually declares the field it names. It is cleared whenever a
	// class is defined, because a class that arrives later can be the answer.
	declaringFields   map[fieldKey]fieldResolution
	fieldOperands     [64]instanceFieldOperand
	instanceAnswers   map[instanceKey]bool // see isInstance; guarded by mu
	classMonitors     map[string]*monitor
	nextExecution     atomic.Uint64
	nextObject        atomic.Uint32
	arraycopyMu       sync.Mutex
	threadMu          sync.Mutex
	threads           map[*Object]*guestThread
	mainThread        *Object
	closeOnce         sync.Once
	closed            chan struct{}
	checkpointMu      sync.Mutex
	checkpointPause   atomic.Pointer[threadBarrier]
	checkpointWake    chan struct{} // guarded by threadMu
	yieldSignal       *yieldSignal  // guarded by threadMu
	aotClasses        map[string]AOTClassMetadata
	aotAddresses      map[uint32]string
	aotRevisions      map[string]uint64 // by class name; see AOTClassRevision
	aotRevision       uint64            // the last revision given out
	aotObjects        map[uint32]aotBinding
	aotInvoker        AOTInvoker
	contextAOTInvoker ContextAOTInvoker
	aotConstructor    AOTConstructor

	initMu       sync.Mutex
	initCond     *sync.Cond
	initializing map[string]bool
	initialized  map[string]bool
	initErrors   map[string]error

	// toStringDepth bounds how deeply objectText may re-enter guest code. A
	// title's toString may itself name another object, so one call can nest;
	// a class whose toString names itself would nest until the Go stack ran
	// out, which is a guest archive deciding how much host stack to use.
	toStringDepth atomic.Int32
}

type execution struct {
	steps        uint64
	nextCheck    uint64 // earlier of the next host turn and the step limit
	yield        func() // owned by one synchronous host invocation
	frames       int
	nativeDepth  int
	threadRuns   int
	id           uint64
	initializing map[string]bool
	thread       *Object
	topFrame     *frame
	wait         *bytecodeThreadWait
	restored     *restoredBytecodeThread
	// framePool is this execution's finished frames, waiting to be lent to the
	// next call it makes. One execution is one guest thread, so nothing here
	// needs a lock. See newFrame.
	framePool []*frame
	// valuePool is the same for the slice an invoke pops its arguments into.
	// See takeValues.
	valuePool [][]Value
	// containerTexts is how many Vector and Hashtable toStrings are running
	// on this execution, each inside the one before; see containerText.
	containerTexts int
}

type ExecutionError struct {
	Class      string
	Method     string
	Descriptor string
	PC         int
	Opcode     byte
	Cause      error
}

func (e *ExecutionError) Error() string {
	return fmt.Sprintf("execute %s.%s%s at pc %d (opcode 0x%02x): %v", e.Class, e.Method, e.Descriptor, e.PC, e.Opcode, e.Cause)
}

func (e *ExecutionError) Unwrap() error {
	return e.Cause
}

func New(source ClassSource, options Options) *VM {
	if options.MaxSteps == 0 {
		options.MaxSteps = 1_000_000
	}
	if options.MaxFrames == 0 {
		options.MaxFrames = 1024
	}
	if options.MaxArrayLength == 0 {
		options.MaxArrayLength = 16 * 1024 * 1024
	}
	if options.MaxHeapBytes == 0 {
		options.MaxHeapBytes = DefaultMaxHeapBytes
	}
	vm := &VM{
		loader: NewLoader(source),
		config: options,
		heap:   newGuestHeap(options.MaxHeapBytes, heapSampleBytes, options.Logger),
		// Asked once here rather than at every instruction. slog evaluates a
		// call's arguments before the handler decides whether to keep them, so
		// an ungated Debug on the interpreter loop formats an opcode and boxes
		// six attributes for every instruction a release build then throws
		// away. That was most of what this runtime cost.
		traceInstructions: options.TraceInstructions && options.Logger != nil &&
			options.Logger.Enabled(context.Background(), slog.LevelDebug),
		natives:         make(map[methodKey]nativeEntry),
		builtinNatives:  make(map[methodKey]bool),
		statics:         make(map[fieldKey]Value),
		internedStrings: make(map[string]*Object),
		classObjects:    make(map[string]*Object),
		declaringFields: make(map[fieldKey]fieldResolution),
		instanceAnswers: make(map[instanceKey]bool),
		classMonitors:   make(map[string]*monitor),
		threads:         make(map[*Object]*guestThread),
		closed:          make(chan struct{}),
		checkpointWake:  make(chan struct{}),
		aotClasses:      make(map[string]AOTClassMetadata),
		aotAddresses:    make(map[uint32]string),
		aotRevisions:    make(map[string]uint64),
		aotObjects:      make(map[uint32]aotBinding),
		initializing:    make(map[string]bool),
		initialized:     make(map[string]bool),
		initErrors:      make(map[string]error),
	}
	vm.initCond = sync.NewCond(&vm.initMu)
	vm.initialized["java/lang/Object"] = true
	// Core exception classes are currently runtime-owned native surfaces rather
	// than class files. Mark Exception initialized so runtime API exceptions can
	// extend it without requiring a java/lang/Exception class file.
	vm.initialized["java/lang/Exception"] = true
	vm.registerBuiltins()
	if err := vm.registerCoreLibrary(); err != nil {
		// The core library is a table in this package rather than anything the
		// caller supplied, so a rejected definition is a mistake in that table
		// and every VM in the process has it. There is nothing a caller could
		// do with the error, and continuing would hand a game a library with a
		// hole in it.
		panic(err)
	}
	return vm
}

// ClassCensus names every class this VM has loaded and every one it was asked
// for and could not find. See Loader.Census.
func (vm *VM) ClassCensus() (loaded []string, missing map[string]string) {
	if vm == nil || vm.loader == nil {
		return nil, nil
	}
	return vm.loader.Census()
}

func (vm *VM) RegisterNative(class, name, descriptor string, method NativeMethod) error {
	if method == nil {
		return fmt.Errorf("native method is nil")
	}
	if _, err := ParseMethodDescriptor(descriptor); err != nil {
		return err
	}
	key := methodKey{class: class, name: name, descriptor: descriptor}
	vm.mu.Lock()
	defer vm.mu.Unlock()
	if _, exists := vm.natives[key]; exists && !vm.builtinNatives[key] {
		// A body is already here and it is not the runtime's own, so it is a
		// library's — the method is implemented, and registering over it would
		// replace behavior a caller of this API did not know was there.
		return fmt.Errorf("native method already registered: %s.%s%s", class, name, descriptor)
	}
	// A platform registration overrides the built-in implementation,
	// including context builtins such as the real-time Thread.sleep.
	delete(vm.builtinNatives, key)
	vm.natives[key] = nativeEntry{plain: method}
	return nil
}

// RegisterContextNative is RegisterNative for an implementation that needs the
// execution it was entered on rather than only the VM. What needs it is a wait:
// whether a platform call may block depends on whether the caller is a thread
// the game started or the Host's own pass — see Invocation.WaitAsGuestThread.
func (vm *VM) RegisterContextNative(class, name, descriptor string, method ContextMethod) error {
	if method == nil {
		return fmt.Errorf("native method is nil")
	}
	if _, err := ParseMethodDescriptor(descriptor); err != nil {
		return err
	}
	key := methodKey{class: class, name: name, descriptor: descriptor}
	vm.mu.Lock()
	defer vm.mu.Unlock()
	if _, exists := vm.natives[key]; exists && !vm.builtinNatives[key] {
		return fmt.Errorf("native method already registered: %s.%s%s", class, name, descriptor)
	}
	delete(vm.builtinNatives, key)
	vm.natives[key] = nativeEntry{context: func(vm *VM, state *execution, arguments []Value) (Value, error) {
		return method(&Invocation{vm: vm, state: state}, arguments)
	}}
	return nil
}

// HasMethodBody reports whether this VM can answer one method call, either
// from a registered native or from a class it can load. A platform that
// publishes a class to guest code without carrying its own body is promising
// the method exists; asking here lets that promise be checked once, rather
// than by the game that eventually calls it.
func (vm *VM) HasMethodBody(class, name, descriptor string) bool {
	key := methodKey{class: class, name: name, descriptor: descriptor}
	vm.mu.RLock()
	_, native := vm.natives[key]
	vm.mu.RUnlock()
	if native {
		return true
	}
	if _, method, err := vm.resolveStaticMethod(class, name, descriptor); err == nil {
		return method.CodeAttribute() != nil
	}
	if _, method, err := vm.resolveInstanceMethod(class, name, descriptor); err == nil {
		return method.CodeAttribute() != nil
	}
	return false
}

func (vm *VM) InvokeStatic(class, name, descriptor string, arguments ...Value) (Value, error) {
	methodType, err := ParseMethodDescriptor(descriptor)
	if err != nil {
		return VoidValue(), err
	}
	if err := validateArguments(arguments, methodType.Parameters); err != nil {
		return VoidValue(), fmt.Errorf("invoke %s.%s%s: %w", class, name, descriptor, err)
	}
	state := vm.newExecution()
	result, err := vm.invokeStatic(state, class, name, descriptor, arguments)
	if err != nil {
		return VoidValue(), err
	}
	if err := validateValue(result, methodType.Return); err != nil {
		return VoidValue(), fmt.Errorf("invoke %s.%s%s returned invalid value: %w", class, name, descriptor, err)
	}
	return result, nil
}

func (vm *VM) InvokeVirtual(receiver *Object, name, descriptor string, arguments ...Value) (Value, error) {
	return vm.InvokeVirtualWithYield(receiver, name, descriptor, nil, arguments...)
}

// InvokeVirtualWithYield lends the owner time at bytecode boundaries. The
// hook stays with this execution, including nested bytecode calls. New
// threads have their own executions and never retain the owner's hook.
func (vm *VM) InvokeVirtualWithYield(receiver *Object, name, descriptor string, yield func(), arguments ...Value) (Value, error) {
	if receiver == nil {
		return VoidValue(), fmt.Errorf("invoke %s%s on null reference", name, descriptor)
	}
	methodType, err := ParseMethodDescriptor(descriptor)
	if err != nil {
		return VoidValue(), err
	}
	if err := validateArguments(arguments, methodType.Parameters); err != nil {
		return VoidValue(), fmt.Errorf("invoke %s.%s%s: %w", receiver.ClassName, name, descriptor, err)
	}
	state := vm.newExecution()
	if yield != nil {
		state.yield = yield
		state.nextCheck = 0
	}
	result, err := vm.invokeInstance(state, receiver.ClassName, receiver, name, descriptor, arguments)
	if err != nil {
		return VoidValue(), err
	}
	if err := validateValue(result, methodType.Return); err != nil {
		return VoidValue(), fmt.Errorf("invoke %s.%s%s returned invalid value: %w", receiver.ClassName, name, descriptor, err)
	}
	return result, nil
}

// InvokeSpecial invokes an instance method using the explicitly named lookup
// class instead of virtual dispatch. Platform AOT bridges use this for
// invokespecial calls into runtime-owned superclass constructors.
func (vm *VM) InvokeSpecial(receiver *Object, className, name, descriptor string, arguments ...Value) (Value, error) {
	if receiver == nil {
		return VoidValue(), fmt.Errorf("invoke special %s.%s%s on null reference", className, name, descriptor)
	}
	if className == "" {
		return VoidValue(), fmt.Errorf("invoke special class name is empty")
	}
	methodType, err := ParseMethodDescriptor(descriptor)
	if err != nil {
		return VoidValue(), err
	}
	if err := validateArguments(arguments, methodType.Parameters); err != nil {
		return VoidValue(), fmt.Errorf("invoke special %s.%s%s: %w", className, name, descriptor, err)
	}
	state := vm.newExecution()
	result, err := vm.invokeInstance(state, className, receiver, name, descriptor, arguments)
	if err != nil {
		return VoidValue(), err
	}
	if err := validateValue(result, methodType.Return); err != nil {
		return VoidValue(), fmt.Errorf("invoke special %s.%s%s returned invalid value: %w", className, name, descriptor, err)
	}
	return result, nil
}

// NewObject allocates a guest object and invokes the constructor declared by
// that class. Class initialization and constructor execution share one set of
// instruction and frame limits.
func (vm *VM) NewObject(className, descriptor string, arguments ...Value) (*Object, error) {
	return vm.constructObject(className, descriptor, true, arguments)
}

// NewHostObject is NewObject for an object the host makes for itself, where a
// refusal would reach the host rather than a guest that can catch it: the
// value an event carries from a tick to a listener. The object is charged to
// the heap budget and never refused, as NewString is; what its constructor
// allocates is charged as the guest's.
func (vm *VM) NewHostObject(className, descriptor string, arguments ...Value) (*Object, error) {
	return vm.constructObject(className, descriptor, false, arguments)
}

func (vm *VM) constructObject(className, descriptor string, refuse bool, arguments []Value) (*Object, error) {
	methodType, err := ParseMethodDescriptor(descriptor)
	if err != nil {
		return nil, err
	}
	if methodType.Return.Kind != TypeVoid {
		return nil, fmt.Errorf("constructor descriptor must return void: %s", descriptor)
	}
	if err := validateArguments(arguments, methodType.Parameters); err != nil {
		return nil, fmt.Errorf("construct %s%s: %w", className, descriptor, err)
	}

	class, err := vm.loader.Load(className)
	if err != nil {
		return nil, err
	}
	constructor := class.FindMethod("<init>", descriptor)
	if constructor == nil || constructor.AccessFlags&0x0008 != 0 {
		return nil, fmt.Errorf("constructor not found: %s%s", className, descriptor)
	}

	state := vm.newExecution()
	object, err := vm.allocateObject(state, className, refuse)
	if err != nil {
		return nil, err
	}
	if _, err := vm.invokeInstance(state, className, object, "<init>", descriptor, arguments); err != nil {
		return nil, fmt.Errorf("construct %s%s: %w", className, descriptor, err)
	}
	return object, nil
}

// IsSubclassOf reports whether className is superName itself or reaches it by
// following the guest class hierarchy. The traversal is bounded because class
// files are untrusted input.
func (vm *VM) IsSubclassOf(className, superName string) (bool, error) {
	if className == "" || superName == "" {
		return false, fmt.Errorf("class names must not be empty")
	}
	visited := make(map[string]bool)
	for depth, current := 0, className; current != ""; depth++ {
		if current == superName {
			return true, nil
		}
		if depth >= vm.config.MaxFrames {
			return false, fmt.Errorf("class hierarchy from %s exceeds limit %d", className, vm.config.MaxFrames)
		}
		if visited[current] {
			return false, fmt.Errorf("cyclic class hierarchy at %s", current)
		}
		visited[current] = true
		// java/lang/Object is runtime-owned and has no class-file source. It is
		// the terminal superclass when the requested type did not match above.
		if current == "java/lang/Object" {
			return false, nil
		}
		if parent := runtimeClassParent(current); parent != "" {
			current = parent
			continue
		}
		if class, ok := vm.AOTClass(current); ok {
			current = class.SuperName
			continue
		}
		class, err := vm.loader.Load(current)
		if err != nil {
			return false, err
		}
		current = class.SuperName
	}
	return false, nil
}

func (vm *VM) invokeStatic(state *execution, className, name, descriptor string, arguments []Value) (Value, error) {
	key := methodKey{class: className, name: name, descriptor: descriptor}
	vm.mu.RLock()
	entry := vm.natives[key]
	vm.mu.RUnlock()
	if entry.context != nil || entry.plain != nil {
		result, err := vm.callNative(state, entry, arguments)
		if err != nil {
			return VoidValue(), fmt.Errorf("native %s.%s%s: %w", className, name, descriptor, err)
		}
		methodType, _ := ParseMethodDescriptor(descriptor)
		if err := validateValue(result, methodType.Return); err != nil {
			return VoidValue(), fmt.Errorf("native %s.%s%s returned invalid value: %w", className, name, descriptor, err)
		}
		return result, nil
	}

	class, method, err := vm.resolveStaticMethod(className, name, descriptor)
	if err != nil {
		if result, handled, aotErr := vm.invokeAOTFallback(state, className, name, descriptor, arguments); handled {
			return result, aotErr
		}
		return VoidValue(), err
	}
	if name != "<clinit>" {
		if err := vm.ensureInitialized(state, class.Name); err != nil {
			return VoidValue(), err
		}
	}
	code := method.CodeAttribute()
	if code == nil {
		return VoidValue(), fmt.Errorf("method has no code: %s.%s%s", class.Name, name, descriptor)
	}
	return vm.execute(state, class, method, code, arguments)
}

func (vm *VM) invokeInstance(
	state *execution,
	lookupClass string,
	receiver *Object,
	name string,
	descriptor string,
	arguments []Value,
) (Value, error) {
	if receiver == nil {
		return VoidValue(), guestException("java/lang/NullPointerException", "invoke "+name+descriptor)
	}
	combined := make([]Value, 0, len(arguments)+1)
	combined = append(combined, ReferenceValue(receiver))
	combined = append(combined, arguments...)
	return vm.invokeInstanceReceived(state, lookupClass, receiver, name, descriptor, combined)
}

// invokeInstanceReceived is invokeInstance with the receiver already in front
// of the arguments, which is the shape every callee here wants: a bytecode
// frame's locals start with `this`, and a native's argument list does too.
//
// It exists because building that slice was the single largest allocation in
// this runtime — eighty per cent of everything a title allocated, one make per
// guest method call, on top of the one the interpreter had already made to pop
// the arguments off the stack. The interpreter now pops into a slice with the
// receiver's slot in front of it and calls this directly, so a call allocates
// once instead of twice. The wrapper above stays for the callers that hold the
// receiver and the arguments apart, which is every Host-side entry point.
func (vm *VM) invokeInstanceReceived(
	state *execution,
	lookupClass string,
	receiver *Object,
	name string,
	descriptor string,
	combined []Value,
) (Value, error) {
	class, method, resolveErr := vm.resolveInstanceMethod(lookupClass, name, descriptor)
	var contextNative contextNativeMethod
	var native NativeMethod
	// A synchronized method implemented in Go still holds the receiver's
	// monitor. The interpreter takes it below for a bytecode body, and a
	// library method that says synchronized — java/util/Vector says it on
	// nearly all of them — would quietly stop being one when its body moved
	// out of bytecode.
	synchronizedNative := false
	if resolveErr == nil {
		synchronizedNative = method.AccessFlags&0x0020 != 0
		vm.mu.RLock()
		entry := vm.natives[methodKey{class: class.Name, name: name, descriptor: descriptor}]
		vm.mu.RUnlock()
		contextNative, native = entry.context, entry.plain
	} else {
		entry := vm.resolveNativeEntry(lookupClass, name, descriptor)
		contextNative, native = entry.context, entry.plain
	}
	if contextNative != nil || native != nil {
		if synchronizedNative {
			state.wait = &bytecodeThreadWait{kind: "native-monitor", arguments: combined}
			if err := vm.enterMonitor(state, vm.monitorOf(receiver)); err != nil {
				state.wait = nil
				return VoidValue(), err
			}
			state.wait = nil
		}
		result, err := vm.callNative(state, nativeEntry{context: contextNative, plain: native}, combined)
		if synchronizedNative {
			if exitErr := vm.monitorOf(receiver).exit(state.id); err == nil && exitErr != nil {
				err = exitErr
			}
		}
		if err != nil {
			return VoidValue(), fmt.Errorf("native %s.%s%s: %w", lookupClass, name, descriptor, err)
		}
		methodType, _ := ParseMethodDescriptor(descriptor)
		if err := validateValue(result, methodType.Return); err != nil {
			return VoidValue(), fmt.Errorf("native %s.%s%s returned invalid value: %w", lookupClass, name, descriptor, err)
		}
		return result, nil
	}
	if resolveErr != nil {
		// The receiver's dynamic class dispatches AOT virtual calls.
		dispatchClass := lookupClass
		if receiver.ClassName != "" {
			dispatchClass = receiver.ClassName
		}
		if result, handled, aotErr := vm.invokeAOTFallback(state, dispatchClass, name, descriptor, combined); handled {
			return result, aotErr
		}
		return VoidValue(), resolveErr
	}
	code := method.CodeAttribute()
	if code == nil {
		return VoidValue(), fmt.Errorf("method has no code: %s.%s%s", class.Name, name, descriptor)
	}
	return vm.execute(state, class, method, code, combined)
}

func (vm *VM) resolveStaticMethod(className, name, descriptor string) (*classfile.Class, *classfile.Member, error) {
	referenced := className
	for depth := 0; className != ""; depth++ {
		if depth >= maxSuperclassDepth {
			return nil, nil, superclassChainTooDeep(referenced)
		}
		class, err := vm.loader.Load(className)
		if err != nil {
			return nil, nil, unresolvedMethod(referenced, className, name, descriptor, err)
		}
		if method := class.FindMethod(name, descriptor); method != nil {
			if method.AccessFlags&0x0008 == 0 {
				return nil, nil, fmt.Errorf("method is not static: %s.%s%s", class.Name, name, descriptor)
			}
			return class, method, nil
		}
		className = class.SuperName
	}
	return nil, nil, fmt.Errorf("static method not found: %s.%s%s", referenced, name, descriptor)
}

// unresolvedMethod reports a resolution that ran off the end of a class chain.
//
// Which class is worth naming depends on where the walk stopped. Failing on
// the referenced class itself is a missing class, and its name is the answer.
// Failing further up means the chain reached a class the runtime owns rather
// than one the game ships — java/lang/Object, almost always — and reporting
// that name describes the walk instead of the gap: the caller wanted a method
// nothing in the chain declares, and the method is what has to be named.
func unresolvedMethod(referenced, missing, name, descriptor string, err error) error {
	if referenced == missing {
		return err
	}
	return fmt.Errorf("method not found: %s.%s%s (chain reached %s, which is not in the archive)", referenced, name, descriptor, missing)
}

func (vm *VM) resolveInstanceMethod(className, name, descriptor string) (*classfile.Class, *classfile.Member, error) {
	referenced := className
	for depth := 0; className != ""; depth++ {
		if depth >= maxSuperclassDepth {
			return nil, nil, superclassChainTooDeep(referenced)
		}
		class, err := vm.loader.Load(className)
		if err != nil {
			return nil, nil, unresolvedMethod(referenced, className, name, descriptor, err)
		}
		if method := class.FindMethod(name, descriptor); method != nil {
			if method.AccessFlags&0x0008 != 0 {
				return nil, nil, fmt.Errorf("method is static: %s.%s%s", class.Name, name, descriptor)
			}
			return class, method, nil
		}
		className = class.SuperName
	}
	return nil, nil, fmt.Errorf("instance method not found: %s%s", name, descriptor)
}

// maxSuperclassDepth bounds every walk up a superclass chain a class file
// supplies. The loader does not look at the chain, so a class that names
// itself, or two that name each other, would otherwise be followed for ever
// by a loop that spends no instruction and never checks Close. No class
// library or title comes near this depth; the deepest chains are a handful of
// classes below Object.
const maxSuperclassDepth = 64

func superclassChainTooDeep(className string) error {
	return fmt.Errorf("superclass chain of %s exceeds %d classes or is cyclic", className, maxSuperclassDepth)
}

func validateArguments(arguments []Value, parameters []Type) error {
	if len(arguments) != len(parameters) {
		return fmt.Errorf("expected %d arguments, got %d", len(parameters), len(arguments))
	}
	for index, parameter := range parameters {
		if err := validateValue(arguments[index], parameter); err != nil {
			return fmt.Errorf("argument %d: %w", index, err)
		}
	}
	return nil
}

func (vm *VM) newExecution() *execution {
	return &execution{
		nextCheck:    vm.config.MaxSteps,
		id:           vm.nextExecution.Add(1),
		initializing: make(map[string]bool),
	}
}

// Use one comparison per opcode even when a foreground callback is
// installed. Nested frames share the same count. A restored thread has
// nextCheck zero and rechecks its saved budget before the first opcode.
func (vm *VM) checkSteps(state *execution) error {
	if state.steps >= vm.config.MaxSteps {
		if err := vm.renewSteps(state); err != nil {
			return err
		}
	}
	state.nextCheck = vm.config.MaxSteps
	if state.yield != nil {
		state.yield()
		state.nextCheck = state.steps + min(uint64(4096), vm.config.MaxSteps-state.steps)
	}
	return nil
}

// renewSteps answers an exhausted step budget: without a platform hook the
// limit stands, and with one a granted window starts the count again.
func (vm *VM) renewSteps(state *execution) error {
	if vm.config.RenewSteps == nil {
		return ErrStepLimit
	}
	if err := vm.config.RenewSteps(); err != nil {
		return err
	}
	state.steps = 0
	return nil
}

func (vm *VM) classMonitor(className string) *monitor {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	result := vm.classMonitors[className]
	if result == nil {
		result = &monitor{}
		vm.classMonitors[className] = result
	}
	return result
}

// resolveNativeEntry walks a class chain for a registered body. It was two
// walks, one per kind, which asked the same chain the same question twice.
func (vm *VM) resolveNativeEntry(className, name, descriptor string) nativeEntry {
	for depth := 0; className != "" && depth < maxSuperclassDepth; depth++ {
		key := methodKey{class: className, name: name, descriptor: descriptor}
		vm.mu.RLock()
		entry := vm.natives[key]
		vm.mu.RUnlock()
		if entry.plain != nil || entry.context != nil {
			return entry
		}
		class, err := vm.loader.Load(className)
		if err != nil {
			if parent := runtimeClassParent(className); parent != "" {
				className = parent
				continue
			}
			if className != "java/lang/Object" {
				className = "java/lang/Object"
				continue
			}
			return nativeEntry{}
		}
		className = class.SuperName
	}
	return nativeEntry{}
}

// StaticField reads a static field from outside the interpreter, running the
// class initializer first if it has not run. A platform needs this to reach a
// constant a runtime-owned class publishes — MIDP's List.SELECT_COMMAND is
// created by <clinit>, so there is nowhere else to read it from.
func (vm *VM) StaticField(class, name, descriptor string) (Value, error) {
	return vm.staticValue(vm.newExecution(), classfile.Reference{
		Kind:       classfile.FieldReference,
		Class:      class,
		Name:       name,
		Descriptor: descriptor,
	})
}

// SetStaticField writes a static field from outside the interpreter, running
// the class initializer first for the reason StaticField does. It is how a
// platform publishes a device fact a runtime-owned class exposes as a field
// rather than as a method: the class file cannot know the screen it will run
// on, and a game reads the field directly.
func (vm *VM) SetStaticField(class, name, descriptor string, value Value) error {
	return vm.setStaticValue(vm.newExecution(), classfile.Reference{
		Kind:       classfile.FieldReference,
		Class:      class,
		Name:       name,
		Descriptor: descriptor,
	}, value)
}

// staticValue and setStaticValue initialize the class or interface that
// declares the field, which is what getstatic and putstatic do (JVMS 5.5). The
// reference names the type the source expression had: an interface constant
// read inside an implementing class names the class, and an inherited static
// read through a subclass names the subclass. Initializing the named class
// instead left an interface's initializer unrun, so its arrays read as null,
// and ran a subclass's initializer the program had not reached.
func (vm *VM) staticValue(state *execution, reference classfile.Reference) (Value, error) {
	resolved := vm.resolveFieldReference(reference)
	if err := vm.ensureInitialized(state, resolved.Class); err != nil {
		return VoidValue(), err
	}
	typeInfo, err := ParseFieldDescriptor(reference.Descriptor)
	if err != nil {
		return VoidValue(), err
	}
	key := fieldKey{class: resolved.Class, name: resolved.Name, descriptor: resolved.Descriptor}
	vm.mu.RLock()
	value, ok := vm.statics[key]
	vm.mu.RUnlock()
	if !ok {
		value = zeroValue(typeInfo)
	}
	return value, nil
}

func (vm *VM) setStaticValue(state *execution, reference classfile.Reference, value Value) error {
	resolved := vm.resolveFieldReference(reference)
	if err := vm.ensureInitialized(state, resolved.Class); err != nil {
		return err
	}
	typeInfo, err := ParseFieldDescriptor(reference.Descriptor)
	if err != nil {
		return err
	}
	if err := validateValue(value, typeInfo); err != nil {
		return err
	}
	key := fieldKey{class: resolved.Class, name: resolved.Name, descriptor: resolved.Descriptor}
	vm.mu.Lock()
	vm.statics[key] = value
	vm.mu.Unlock()
	return nil
}

func (vm *VM) newObject(state *execution, className string) (*Object, error) {
	return vm.allocateObject(state, className, true)
}

// allocateObject is newObject with a choice of whether the heap budget may
// refuse the object or only charges it.
func (vm *VM) allocateObject(state *execution, className string, refuse bool) (*Object, error) {
	if err := vm.ensureInitialized(state, className); err != nil {
		return nil, err
	}
	// Object is provided by the runtime native boundary rather than a class
	// file. Guest bytecode may still instantiate it directly. The runtime's own
	// Throwable types are the same case: they have a parent and a pair of
	// constructors and no class file, and bytecode throws them by name —
	// runtime-owned library code that raises one is the caller here, not only
	// the game.
	if className != "java/lang/Object" {
		if _, err := vm.loader.Load(className); err != nil {
			if runtimeClassParent(className) == "" {
				return nil, err
			}
		}
	}
	object := &Object{ClassName: className, Fields: make(map[string]Value)}
	if refuse {
		if err := vm.chargeObject(object, objectHeapBytes); err != nil {
			return nil, err
		}
	} else {
		weight, _ := vm.heap.charge(objectHeapBytes, false)
		vm.recordHeapObject(weight, object)
	}
	vm.objectIdentity(object)
	return object, nil
}

// Field reads one instance field of an object, the way getfield does. A method
// body written in Go needs it for the same reason bytecode needed the opcode:
// the object holds the state its class declared, including the fields a
// subclass in the game can see.
func (vm *VM) Field(object *Object, className, name, descriptor string) (Value, error) {
	return vm.instanceValue(object, nil, 0, classfile.Reference{
		Kind:       classfile.FieldReference,
		Class:      className,
		Name:       name,
		Descriptor: descriptor,
	})
}

// SetField writes one instance field, the putfield to Field's getfield.
func (vm *VM) SetField(object *Object, className, name, descriptor string, value Value) error {
	return vm.setInstanceValue(object, nil, 0, classfile.Reference{
		Kind:       classfile.FieldReference,
		Class:      className,
		Name:       name,
		Descriptor: descriptor,
	}, value)
}

// Each getfield or putfield points into the caller's immutable pool.
// Cache only the type and resolved key. Values, receiver checks, object
// locking and store notifications still belong to each access.
type instanceFieldOperand struct {
	owner *classfile.Class
	key   string
	index uint16
	kind  TypeKind
}

func (vm *VM) instanceField(owner *classfile.Class, index uint16, ref classfile.Reference) (instanceFieldOperand, error) {
	slot := int(index) % len(vm.fieldOperands)
	if owner != nil {
		vm.mu.RLock()
		cached := vm.fieldOperands[slot]
		vm.mu.RUnlock()
		if cached.owner == owner && cached.index == index {
			return cached, nil
		}
	}
	typ, err := ParseFieldDescriptor(ref.Descriptor)
	if err != nil {
		return instanceFieldOperand{}, err
	}
	resolved := vm.resolveField(ref.Class, ref.Name, ref.Descriptor)
	field := instanceFieldOperand{owner: owner, index: index, kind: typ.Kind, key: resolved.key}
	if owner != nil {
		vm.mu.Lock()
		// A class definition or restore can clear the resolution in between.
		if vm.declaringFields[fieldKey{class: ref.Class, name: ref.Name, descriptor: ref.Descriptor}] == resolved {
			vm.fieldOperands[slot] = field
		}
		vm.mu.Unlock()
	}
	return field, nil
}

func (vm *VM) instanceValue(object *Object, owner *classfile.Class, index uint16, reference classfile.Reference) (Value, error) {
	if object == nil {
		return VoidValue(), guestException("java/lang/NullPointerException", "get field "+reference.Class+"."+reference.Name)
	}
	field, err := vm.instanceField(owner, index, reference)
	if err != nil {
		return VoidValue(), err
	}
	object.fieldMu.RLock()
	value, ok := object.Fields[field.key]
	object.fieldMu.RUnlock()
	if !ok {
		value = zeroValue(Type{Kind: field.kind})
	}
	return value, nil
}

func (vm *VM) setInstanceValue(object *Object, owner *classfile.Class, index uint16, reference classfile.Reference, value Value) error {
	if object == nil {
		return guestException("java/lang/NullPointerException", "put field "+reference.Class+"."+reference.Name)
	}
	field, err := vm.instanceField(owner, index, reference)
	if err != nil {
		return err
	}
	if err := validateValue(value, Type{Kind: field.kind}); err != nil {
		return err
	}
	object.SetFieldValue(field.key, value)
	return nil
}

// fieldReferenceKey names a field the way an object's field map does and the
// way HeapField.Key does, so a tool reading the heap and the interpreter
// writing it agree on what a field is called. Statics are keyed by a struct
// rather than by this string, but a store observer is shown this form for both
// so that an observer has one thing to match on.
func fieldReferenceKey(reference classfile.Reference) string {
	return reference.Class + "." + reference.Name + ":" + reference.Descriptor
}

// resolveFieldReference answers the reference a field access is really about:
// the same field on the class that declares it.
//
// A compiler names a field reference after the type the source expression had,
// not after the class the field is declared on, so a subclass reading an
// inherited field emits its own name — `Sub.buf` for a field java/io's stream
// declares, `Sub.v` for one its own superclass declares. Storing under the name
// as written puts the subclass's read and the superclass's write in two
// different slots, and the read answers a zero that was never written. The
// specification's field resolution is this walk, and it is what makes the two
// meet.
func (vm *VM) resolveFieldReference(reference classfile.Reference) classfile.Reference {
	declaring := vm.declaringFieldClass(reference.Class, reference.Name, reference.Descriptor)
	if declaring == reference.Class {
		return reference
	}
	resolved := reference
	resolved.Class = declaring
	return resolved
}

// declaringFieldClass walks a reference's class chain for the class that
// declares the field, and answers the referenced class itself when nothing in
// the chain does — a field an object carries without any class declaring it is
// the arrangement a platform's own objects use, and it keeps the name it was
// written under.
// fieldResolution is what a field reference resolves to, cached together
// because the two are wanted together. The key is the string an object's field
// map is keyed by, and composing it is a five-part concatenation and an
// allocation — on a path that runs on every `getfield` and every `putfield`,
// which was 5% of a guest call loop on its own.
type fieldResolution struct {
	class string
	key   string
}

func (vm *VM) declaringFieldClass(className, name, descriptor string) string {
	return vm.resolveField(className, name, descriptor).class
}

func (vm *VM) resolveField(className, name, descriptor string) fieldResolution {
	key := fieldKey{class: className, name: name, descriptor: descriptor}
	vm.mu.RLock()
	cached, ok := vm.declaringFields[key]
	vm.mu.RUnlock()
	if ok {
		return cached
	}
	declaring := className
	// The loader does not check the chain for a cycle, so the counter is what
	// bounds it.
	for current, depth := className, 0; current != "" && depth < maxFieldResolutionDepth; depth++ {
		class, err := vm.loader.Load(current)
		if err != nil {
			break
		}
		if class.FindField(name, descriptor) != nil {
			declaring = current
			break
		}
		// A static final may be declared on an interface, which is why
		// resolution searches them before the superclass.
		if found, ok := vm.declaringInterfaceField(class, name, descriptor, depth); ok {
			declaring = found
			break
		}
		current = class.SuperName
	}
	resolution := fieldResolution{
		class: declaring,
		key:   declaring + "." + name + ":" + descriptor,
	}
	vm.mu.Lock()
	vm.declaringFields[key] = resolution
	vm.mu.Unlock()
	return resolution
}

// declaringInterfaceField searches a class's superinterfaces for the field.
func (vm *VM) declaringInterfaceField(class *classfile.Class, name, descriptor string, depth int) (string, bool) {
	if depth >= maxFieldResolutionDepth {
		return "", false
	}
	for _, interfaceName := range class.Interfaces {
		declared, err := vm.loader.Load(interfaceName)
		if err != nil {
			continue
		}
		if declared.FindField(name, descriptor) != nil {
			return interfaceName, true
		}
		if found, ok := vm.declaringInterfaceField(declared, name, descriptor, depth+1); ok {
			return found, true
		}
	}
	return "", false
}

// maxFieldResolutionDepth bounds the walk a field reference takes through a
// chain a game supplies.
const maxFieldResolutionDepth = 64

// NewArray creates a guest array of the given component type and length for a
// native service that has to hand one back. It applies the same limits the
// interpreter's own array creation does.
func (vm *VM) NewArray(component Type, length int32) (*Object, error) {
	return vm.newArray(component, length)
}

func (vm *VM) newArray(component Type, length int32) (*Object, error) {
	return vm.makeArray(component, length, true)
}

// makeArray is newArray with a choice of whether the heap budget may refuse
// the array or only charges it.
func (vm *VM) makeArray(component Type, length int32, refuse bool) (*Object, error) {
	if length < 0 {
		return nil, guestException("java/lang/NegativeArraySizeException", fmt.Sprintf("length %d", length))
	}
	if int64(length) > int64(vm.config.MaxArrayLength) {
		return nil, fmt.Errorf("array size %d exceeds limit %d", length, vm.config.MaxArrayLength)
	}
	// Charged before anything is made, so an array the budget cannot hold is
	// refused without the host committing it first.
	weight, err := vm.heap.charge(arrayHeapBytes+int64(length)*valueHeapBytes, refuse)
	if err != nil {
		return nil, err
	}
	values := make([]Value, int(length))
	for index := range values {
		values[index] = zeroValue(component)
	}
	object := &Object{
		ClassName: "[" + component.Descriptor(),
		Native:    &Array{Component: component, storage: valueStorage(values)},
	}
	vm.recordHeapArray(weight, object, values)
	vm.objectIdentity(object)
	return object, nil
}

// newMultiArray is multianewarray. Each array it makes is held to
// MaxArrayLength as any array is, and the whole instruction is held to what one
// array of that length costs, because dimensions that each pass alone — new
// int[16384][16384] — would otherwise commit gigabytes in one instruction. The
// arrays count as well as their elements, an array object at about the cost of
// multiArrayObjectCost elements, so a wide first dimension of empty rows is
// bounded too. Real titles allocate grids of thousands of cells against a
// budget of millions, and the same cells allocated a row at a time are not
// limited here.
func (vm *VM) newMultiArray(arrayType Type, lengths []int32) (*Object, error) {
	if arrayType.Kind != TypeArray || arrayType.Component == nil || len(lengths) == 0 {
		return nil, fmt.Errorf("invalid multianewarray type or dimensions")
	}
	// Every count is checked before anything is allocated, including the
	// counts behind a zero one that no array is made for (JVMS multianewarray).
	for _, length := range lengths {
		if length < 0 {
			return nil, guestException("java/lang/NegativeArraySizeException", fmt.Sprintf("length %d", length))
		}
	}
	// An array length is an int32, so no limit above that means anything here,
	// and holding the budget to it keeps every product below in range: the
	// arrays at a level never outnumber the cost already counted.
	budget := min(int64(vm.config.MaxArrayLength), math.MaxInt32)
	arrays, cost := int64(1), int64(0)
	for _, length := range lengths {
		cost += arrays * multiArrayObjectCost
		if cost > budget || int64(length) > (budget-cost)/arrays {
			return nil, fmt.Errorf("multianewarray of %v exceeds limit %d", lengths, vm.config.MaxArrayLength)
		}
		cost += arrays * int64(length)
		if arrays *= int64(length); arrays == 0 {
			break
		}
	}
	return vm.newMultiArrayLevel(arrayType, lengths)
}

// multiArrayObjectCost is what one array object costs, in elements: its
// header, lock and storage descriptor come to about sixteen 24-byte values.
const multiArrayObjectCost = 16

func (vm *VM) newMultiArrayLevel(arrayType Type, lengths []int32) (*Object, error) {
	array, err := vm.newArray(*arrayType.Component, lengths[0])
	if err != nil {
		return nil, err
	}
	if len(lengths) == 1 {
		return array, nil
	}
	if arrayType.Component.Kind != TypeArray {
		return nil, fmt.Errorf("multianewarray has more dimensions than its type")
	}
	storage := array.Native.(*Array)
	for index := 0; index < storage.Length(); index++ {
		child, err := vm.newMultiArrayLevel(*arrayType.Component, lengths[1:])
		if err != nil {
			return nil, err
		}
		if err := storage.Store(index, ReferenceValue(child)); err != nil {
			return nil, err
		}
	}
	return array, nil
}

// IsInstance answers `instanceof` for a native method holding a reference it
// was handed. It follows both superclass and superinterface relationships,
// including interfaces inherited through another interface.
func (vm *VM) IsInstance(object *Object, target string) bool {
	return vm.isInstance(object, target)
}

// Bound broad interface graphs as well as the distinct type loads limited by
// MaxFrames. Repeated edges still cost work even when their type was visited.
const maxInstanceRelations = 1 << 16

// instanceKey is a class and a type isInstance was asked whether its
// instances are.
type instanceKey struct {
	class, target string
}

// maxInstanceAnswers bounds the answers isInstance keeps. Class names and
// targets both come from an archive, which bounds neither how many classes it
// has nor how many types it casts to; at the bound the answers are thrown
// away and found again.
const maxInstanceAnswers = 1 << 12

// isInstance answers whether object is an instance of target. Where a class
// stands in the hierarchy does not change once it is loaded, so the answer
// for a class and a target is kept, and a title that casts the same objects
// to the same types every frame walks the hierarchy once: a walk costs a load
// for every class on the way, a kept answer one map lookup, and on an M1
// BenchmarkInstanceQuery put a kept answer at 18 ns against 22 ns walked for
// the superclass, 52 ns for an interface it implements and 98 ns for a type
// the class is not. A class defined later can change an answer — a name that
// would not load may load now — so defining one throws the answers away, as
// it does the field resolutions.
func (vm *VM) isInstance(object *Object, target string) bool {
	if object == nil {
		return false
	}
	if object.ClassName == target || target == "java/lang/Object" {
		return true
	}
	if len(object.ClassName) > 0 && object.ClassName[0] == '[' {
		return target == "java/lang/Cloneable" || target == "java/io/Serializable"
	}
	key := instanceKey{class: object.ClassName, target: target}
	vm.mu.RLock()
	answer, ok := vm.instanceAnswers[key]
	vm.mu.RUnlock()
	if ok {
		return answer
	}
	answer = vm.walkInstance(object.ClassName, target)
	vm.mu.Lock()
	if len(vm.instanceAnswers) >= maxInstanceAnswers {
		clear(vm.instanceAnswers)
	}
	vm.instanceAnswers[key] = answer
	vm.mu.Unlock()
	return answer
}

// walkInstance walks the hierarchy above className, superclasses and
// superinterfaces both, looking for target.
func (vm *VM) walkInstance(className, target string) bool {
	// The classes still to look at, in the order they were met, and every one
	// met so far: the walk never drops a name, so the list is also the set of
	// names seen, searched where it is until it outgrows the buffer it starts
	// in. A slice and a map made for every cast that is not to the object's
	// own class cost a SKT title's checkcast a third more, and its instanceof
	// nearly twice as much, as the superclass chain alone used to.
	var buffer [16]string
	pending := append(buffer[:0], className)
	var seen map[string]bool
	relations := 0
	for next := 0; next < len(pending); next++ {
		if next >= vm.config.MaxFrames {
			return false
		}
		class, err := vm.loader.Load(pending[next])
		if err != nil {
			continue
		}
		for index := -1; index < len(class.Interfaces); index++ {
			parent := class.SuperName
			if index >= 0 {
				parent = class.Interfaces[index]
			}
			if relations >= maxInstanceRelations {
				return false
			}
			relations++
			if parent == "" {
				continue
			}
			if parent == target {
				return true
			}
			if parent == ObjectClass {
				continue
			}
			if seen != nil {
				if seen[parent] {
					continue
				}
			} else if slices.Contains(pending, parent) {
				continue
			}
			if seen == nil && len(pending) == len(buffer) {
				seen = make(map[string]bool, 4*len(buffer))
				for _, held := range pending {
					seen[held] = true
				}
			}
			if seen != nil {
				seen[parent] = true
			}
			pending = append(pending, parent)
		}
	}
	return false
}

func (vm *VM) objectIdentity(object *Object) uint32 {
	if object == nil {
		return 0
	}
	if identity := object.identity.Load(); identity != 0 {
		return identity
	}
	candidate := vm.nextObject.Add(1)
	if candidate == 0 {
		candidate = vm.nextObject.Add(1)
	}
	if object.identity.CompareAndSwap(0, candidate) {
		return candidate
	}
	return object.identity.Load()
}

func (vm *VM) ensureInitialized(state *execution, className string) error {
	if state.initializing[className] {
		return nil
	}

	vm.initMu.Lock()
	for vm.initializing[className] {
		vm.initCond.Wait()
	}
	if vm.initialized[className] {
		vm.initMu.Unlock()
		return nil
	}
	if err := vm.initErrors[className]; err != nil {
		vm.initMu.Unlock()
		return fmt.Errorf("class initialization previously failed for %s: %w", className, err)
	}
	vm.initializing[className] = true
	vm.initMu.Unlock()

	state.initializing[className] = true
	err := vm.initializeClass(state, className)
	delete(state.initializing, className)
	// An OutOfMemoryError leaves the class uninitialized rather than in error,
	// so its next use initializes it again from the start; JVMS 5.5 would mark
	// it erroneous for good. The error is the heap budget's, which counts what
	// this runtime spends rather than what a handset did, and it can now land
	// inside an initializer a handset's built-in classes could not fail in —
	// cached, the class failed at every later use however much the title
	// freed, and every later quick save was refused.
	outOfMemory := err != nil && vm.IsGuestException(err, "java/lang/OutOfMemoryError")

	vm.initMu.Lock()
	delete(vm.initializing, className)
	switch {
	case err == nil:
		vm.initialized[className] = true
	case !outOfMemory:
		vm.initErrors[className] = err
	}
	vm.initCond.Broadcast()
	vm.initMu.Unlock()
	return err
}

func (vm *VM) initializeClass(state *execution, className string) error {
	class, err := vm.loader.Load(className)
	if err != nil {
		// A runtime-owned Throwable has no class file to initialize, and no
		// statics behind it either.
		if runtimeClassParent(className) != "" {
			return nil
		}
		return err
	}
	// The statics are prepared first, ConstantValue included (JVMS 5.4.2, and
	// step 6 of 5.5, before step 7 initializes the superclass): a superclass's
	// or superinterface's initializer may store into this class's statics
	// while its initialization is under way, and the store stands. Prepared
	// afterwards, the store was reset to zero.
	if err := vm.initializeStaticFields(class); err != nil {
		return err
	}
	if err := vm.seedDefinedConstants(className); err != nil {
		return err
	}
	if class.SuperName != "" {
		if err := vm.ensureInitialized(state, class.SuperName); err != nil {
			return err
		}
	}
	if class.AccessFlags&AccessInterface == 0 {
		if err := vm.initializeDefaultMethodInterfaces(state, class); err != nil {
			return err
		}
	}
	initializer := class.FindMethod("<clinit>", "()V")
	if initializer == nil {
		return nil
	}
	code := initializer.CodeAttribute()
	if code == nil {
		// A class declared in Go writes its initializer as a method body like
		// any other, so the class initializer is a native here rather than
		// bytecode.
		if _, err := vm.invokeStatic(state, className, "<clinit>", "()V", nil); err != nil {
			return fmt.Errorf("initialize class %s: %w", className, err)
		}
		return nil
	}
	_, err = vm.execute(state, class, initializer, code, nil)
	if err != nil {
		return fmt.Errorf("initialize class %s: %w", className, err)
	}
	return nil
}

// initializeDefaultMethodInterfaces is the second half of step 7 of JVMS 5.5
// for a class: after its superclass, every superinterface that declares a
// non-abstract instance method (a default method) is initialized, and no other
// interface is. The order is a walk of the class's direct interfaces in
// declaration order in which an interface's own superinterfaces come before
// it. The superclass's interfaces are its own initialization's business.
//
// Only a class file of version 52 or later can declare such a method, so for
// the CLDC-era archives this runtime runs the walk finds nothing to initialize.
// It still visits each interface once and loads it, which is the cost of
// asking. An interface that cannot be loaded is passed over rather than
// failing the class, and is not recorded as missing: the loader resolves
// interfaces lazily, a title may name one the platform does not declare and
// never reach it, and nothing was initialized for it before.
// The interface graph comes from class files, so a diamond is visited once and
// the walk is held to MaxFrames interfaces and maxInstanceRelations edges.
func (vm *VM) initializeDefaultMethodInterfaces(state *execution, class *classfile.Class) error {
	if len(class.Interfaces) == 0 {
		return nil
	}
	visited := make(map[string]bool, len(class.Interfaces))
	edges := 0
	var walk func(names []string) error
	walk = func(names []string) error {
		for _, name := range names {
			if edges++; edges > maxInstanceRelations {
				return fmt.Errorf("superinterfaces of %s exceed %d edges", class.Name, maxInstanceRelations)
			}
			if visited[name] {
				continue
			}
			if len(visited) >= vm.config.MaxFrames {
				return fmt.Errorf("superinterfaces of %s exceed %d interfaces", class.Name, vm.config.MaxFrames)
			}
			visited[name] = true
			declared, found := vm.loader.Probe(name)
			if !found || declared.AccessFlags&AccessInterface == 0 {
				continue
			}
			if err := walk(declared.Interfaces); err != nil {
				return err
			}
			if declaresDefaultMethod(declared) {
				if err := vm.ensureInitialized(state, name); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return walk(class.Interfaces)
}

// declaresDefaultMethod reports whether an interface declares a method that
// is neither abstract nor static, which is what makes JVMS 5.5 initialize it
// with a class that implements it.
func declaresDefaultMethod(class *classfile.Class) bool {
	for _, method := range class.Methods {
		if method.Name != "<clinit>" && method.AccessFlags&(AccessAbstract|AccessStatic) == 0 {
			return true
		}
	}
	return false
}

func (vm *VM) initializeStaticFields(class *classfile.Class) error {
	for _, field := range class.Fields {
		if field.AccessFlags&0x0008 == 0 {
			continue
		}
		typeInfo, err := ParseFieldDescriptor(field.Descriptor)
		if err != nil {
			return err
		}
		value := zeroValue(typeInfo)
		for _, attribute := range field.Attributes {
			if attribute.Name != "ConstantValue" {
				continue
			}
			if len(attribute.Info) != 2 {
				return fmt.Errorf("invalid ConstantValue on %s.%s", class.Name, field.Name)
			}
			index := uint16(attribute.Info[0])<<8 | uint16(attribute.Info[1])
			value, err = vm.constantValue(class.ConstantPool, index, typeInfo.Slots() == 2)
			if err != nil {
				return err
			}
			if err := validateValue(value, typeInfo); err != nil {
				return err
			}
		}
		key := fieldKey{class: class.Name, name: field.Name, descriptor: field.Descriptor}
		vm.mu.Lock()
		vm.statics[key] = value
		vm.mu.Unlock()
	}
	return nil
}

// SetStoreObserver installs f as the observer of guest stores, or clears it
// when f is nil. A platform that watches writes installs one while it has a
// watch and takes it away when the last one goes.
func (vm *VM) SetStoreObserver(f func(StoreEvent)) {
	if vm == nil {
		return
	}
	if f == nil {
		vm.storeObserver.Store(nil)
		return
	}
	vm.storeObserver.Store(&f)
	if vm.config.WorkerIdle != nil {
		vm.wakeIdleYields()
	}
}

// observeStore shows one store to the observer if there is one.
func (vm *VM) observeStore(event StoreEvent) {
	if vm == nil {
		return
	}
	if observe := vm.storeObserver.Load(); observe != nil {
		(*observe)(event)
	}
}

// watchingStores answers whether building a StoreEvent is worth anything. A
// caller that has to compose the event's key first asks this instead of paying
// for a key nobody reads: the point of the observer being a nil pointer is that
// a title nobody is investigating pays a nil check, and a `putfield` that
// composed its own name on the way past was paying rather more.
func (vm *VM) watchingStores() bool {
	return vm != nil && vm.storeObserver.Load() != nil
}
