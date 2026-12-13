package skt

import (
	_ "embed"
	"runtime"
	"testing"
	"time"

	"github.com/movingwoo/wfeature/internal/backend"
)

//go:embed testdata/jvm-contracts.jar
var jvmContractsJAR []byte

// jvmContractsChecks is every bit JVMContractsMIDlet.run sets when each
// contract holds.
const jvmContractsChecks = int32(1)<<11 - 1

func TestMIDletRepeatedInheritedFields(t *testing.T) {
	archive, err := Open(jvmContractsJAR)
	if err != nil {
		t.Fatal(err)
	}
	game, err := Start(archive, testRuntimeOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(game.VM.Close)
	for range 2 {
		if got := invokeFixtureInt(t, game, "JVMContractsMIDlet", "fieldLoop"); got != 47104 {
			t.Fatalf("fieldLoop = %d, want 47104", got)
		}
	}
}

func BenchmarkMIDletFields(b *testing.B) {
	archive, err := Open(jvmContractsJAR)
	if err != nil {
		b.Fatal(err)
	}
	framebuffer, err := backend.NewMemoryFramebuffer(4, 3)
	if err != nil {
		b.Fatal(err)
	}
	game, err := Start(archive, Options{Framebuffer: framebuffer})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(game.VM.Close)
	b.ReportAllocs()
	for b.Loop() {
		v, err := game.VM.InvokeStatic("JVMContractsMIDlet", "fieldLoop", "()I")
		if err != nil {
			b.Fatal(err)
		}
		if got, err := v.Int32(); err != nil || got != 47104 {
			b.Fatalf("result=%d error=%v", got, err)
		}
	}
}

func TestMIDletCollectionHintsKeepDispatchResponsive(t *testing.T) {
	archive, err := Open(jvmContractsJAR)
	if err != nil {
		t.Fatal(err)
	}
	game, err := Start(archive, testRuntimeOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(game.VM.Close)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	got := invokeFixtureInt(t, game, "JVMContractsMIDlet", "collectionRequests")
	runtime.ReadMemStats(&after)
	if got != 24 || after.NumForcedGC != before.NumForcedGC {
		t.Fatalf("switch result = %d, forced collections = %d, want 24 and 0", got, after.NumForcedGC-before.NumForcedGC)
	}
}

// The interpreter and core-library contracts the source review corrected,
// reached through a MIDlet JAR the way a title reaches them: an interface's
// array read through its implementing class, a synchronized toString inside a
// synchronized concatenation, EOFException at the end of a data stream, strict
// number parsing, an empty exception message, a catchable null String
// argument, one Class object per class, wait(0, n) as a timed wait, one lock
// for a static synchronized method and its class literal, a superinterface
// with a default method initialized with its class, and an allocation past
// the heap budget raised as a catchable OutOfMemoryError. Two of them hung for
// ever before, so the run has a deadline.
func TestJVMContractsHoldInAMIDletJAR(t *testing.T) {
	archive, err := Open(jvmContractsJAR)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	options := testRuntimeOptions(t)
	options.SaveStore = backend.NewDirectorySaveStore(t.TempDir())
	runtime, err := Start(archive, options)
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	type answer struct {
		value int32
		err   error
	}
	done := make(chan answer, 1)
	go func() {
		flags, err := runtime.VM.InvokeStatic("JVMContractsMIDlet", "run", "()I")
		if err != nil {
			done <- answer{err: err}
			return
		}
		value, err := flags.Int32()
		done <- answer{value, err}
	}()
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("run() error = %v", got.err)
		}
		if got.value != jvmContractsChecks {
			t.Fatalf("run() = %#x, want %#x (missing %#x): %s", got.value, jvmContractsChecks,
				jvmContractsChecks&^got.value, fixtureString(t, runtime, "JVMContractsMIDlet", "failure"))
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run() still running after 10s")
	}
}
