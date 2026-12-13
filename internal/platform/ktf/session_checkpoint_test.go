package ktf

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	goruntime "runtime"
	"testing"
	"time"
	"weak"

	"github.com/movingwoo/wfeature/internal/armcore"
	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/jvm"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
	"github.com/movingwoo/wfeature/internal/testfixture"
)

func TestRestoreOfflineDialOnlyRepairsPendingRefusal(t *testing.T) {
	client, rt := newTestRuntime(t)
	if err := client.Core().Memory().Map(0x210000, 0x15000, armcore.PermissionReadWrite); err != nil {
		t.Fatal(err)
	}
	write := func(addr, value uint32) {
		t.Helper()
		if err := rt.WriteWord(addr, value); err != nil {
			t.Fatal(err)
		}
	}
	write(0x22481c, 3)
	for _, tc := range []struct {
		operation, socket, active, request, failure uint32
	}{
		{31, 0xffffffff, 1, 1, 1}, // the next poll must report the failure
		{31, 0xffffffff, 0, 0, 0}, // the timeout has already reported it
		{31, 0, 1, 1, 0},
		{30, 0xffffffff, 1, 1, 0},
		{31, 0xffffffff, 2, 1, 0},
	} {
		write(0x2129dc, tc.operation)
		write(0x223fbc, tc.socket)
		write(0x224884, tc.active)
		write(0x22487c, 1)
		write(0x22485c, 0)
		for range 2 {
			if err := rt.restoreOfflineDial(); err != nil {
				t.Fatal(err)
			}
		}
		for addr, want := range map[uint32]uint32{0x22487c: tc.request, 0x22485c: tc.failure, 0x224884: tc.active} {
			if got, err := rt.ReadWord(addr); err != nil || got != want {
				t.Fatalf("%+v: word %x = %d, want %d: %v", tc, addr, got, want, err)
			}
		}
	}
}

func checkpointFixtureSession(t *testing.T, fixture continuationFixture, store backend.SaveStore) *Session {
	t.Helper()
	fixture.client.AttachSaveStore(store)
	return &Session{Archive: &Archive{JAR: &JAR{Client: fixture.client.image}}, Client: fixture.client,
		archiveIdentity: backend.SaveIdentity([]byte("authored checkpoint fixture")),
		options:         SessionOptions{MaxSteps: fixture.client.Core().MaxSteps(), SaveStore: store, Clock: fixture.clock}}
}

// A load restores execution state and leaves the saves alone: what was saved
// after the checkpoint is still there, byte for byte, and nothing is staged or
// set aside beside the save directory. A write the displaced runtime issues
// while it unwinds goes to a store of its own.
func TestSessionCheckpointLeavesLaterSavesAndIsolatesDiscardedWrites(t *testing.T) {
	fixture := newContinuationFixture(t, 1700000000, continuationFixtureOptions{Runnable: true})
	fixture.start(t)
	owner := filepath.Join(t.TempDir(), "owner")
	store := backend.NewDirectorySaveStore(owner)
	if err := store.StoreSave("progress", []byte("saved")); err != nil {
		t.Fatal(err)
	}
	source := checkpointFixtureSession(t, fixture, store)
	source.Client.SaveStore = newCertificateSaveStore(store, []byte("saved certificate"))
	checkpoint, err := source.CaptureCheckpoint(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := backend.EncodeCheckpoint(checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint, err = backend.DecodeCheckpoint(encoded, source.archiveIdentity)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.StoreSaves(map[string][]byte{"progress": []byte("later"), "later-only": {9}}); err != nil {
		t.Fatal(err)
	}
	// This worker exists only in the displaced timeline. Its native deferred
	// save runs while StopThreads unwinds it, after the replacement committed.
	if err := source.Client.vm.RegisterNative("saved/Discard", "run", "()V", func(*jvm.VM, []jvm.Value) (jvm.Value, error) {
		defer func() {
			if err := source.Client.SaveStore.StoreSave("late-discard", []byte("must stay isolated")); err != nil {
				t.Error(err)
			}
		}()
		return jvm.VoidValue(), fixture.runtime.sleepCurrentWorker(time.Hour)
	}); err != nil {
		t.Fatal(err)
	}
	worker, err := source.Client.newGuestWorker(&jvm.Object{ClassName: "saved/Discard"})
	if err != nil {
		t.Fatal(err)
	}
	source.Client.workers = append(source.Client.workers, worker)
	if _, err := source.Client.ServiceThreads(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	options := source.options
	clock := wipicrt.NewManualClock(time.Unix(1900000000, 0))
	options.Clock = clock
	prepared, err := prepareSessionCheckpoint(source.Archive, source.archiveIdentity, checkpoint, options)
	if err != nil {
		t.Fatal(err)
	}
	defer prepared.Discard()
	if calls, first := prepared.PreparationStoreCalls(); calls != 0 {
		t.Fatalf("validation made %d save store calls, the first being %s", calls, first)
	}
	before, err := store.SnapshotSaves()
	if err != nil {
		t.Fatal(err)
	}
	clock.Advance(10 * time.Second)
	old := source.Client
	restored, err := prepared.Commit(t.Context(), source, store)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restored.Client.StopThreads)
	if source.Client != nil || !old.workersStopped || restored.Client == old {
		t.Fatal("old session remained live after adoption")
	}
	if data, _ := old.SaveStore.LoadSave("late-discard"); string(data) != "must stay isolated" {
		t.Fatal("discarded worker did not finish its deferred save")
	}
	after, err := store.SnapshotSaves()
	if err != nil || !reflect.DeepEqual(after, before) {
		t.Fatalf("the load changed the saves: %+v, %v; want them as they were: %+v", after, err, before)
	}
	if data, _ := store.LoadSave("progress"); string(data) != "later" {
		t.Fatalf("the save written after the checkpoint reads %q after the load", data)
	}
	for _, name := range []string{"previous", "next", "intent"} {
		leftover := filepath.Join(filepath.Dir(owner), ".wfeature-quicksave", "owners", "owner", name)
		if _, err := os.Lstat(leftover); !os.IsNotExist(err) {
			t.Fatalf("the load left %s beside the saves: %v", name, err)
		}
	}
	certificate, _ := restored.Client.SaveStore.LoadSave(certificateSaveKey)
	if string(certificate) != "saved certificate" {
		t.Fatal("adoption lost authentication adapter state")
	}
	clock.Advance(29 * time.Millisecond)
	if ran, err := restored.Client.ServiceThreads(t.Context(), 1); err != nil || ran != 0 {
		t.Fatalf("early restored worker = %d, %v", ran, err)
	}
	clock.Advance(time.Millisecond)
	if ran, err := restored.Client.ServiceThreads(t.Context(), 1); err != nil || ran != 1 {
		t.Fatalf("restored worker = %d, %v", ran, err)
	}
	if _, err := restored.CaptureCheckpoint(t.Context()); err != nil {
		t.Fatalf("restored session cannot be captured again: %v", err)
	}
}

// A load that is refused changes nothing: the running session keeps running
// and its saves are what they were. Nothing durable happens in a load any
// more, so the refusals left are the ones about the request itself.
func TestSessionCheckpointRefusalKeepsOriginalRunning(t *testing.T) {
	fixture := newContinuationFixture(t, 1700000000, continuationFixtureOptions{})
	fixture.start(t)
	store, err := backend.NewMemorySaveStore([]backend.SaveEntry{{Key: "progress", Data: []byte("current")}})
	if err != nil {
		t.Fatal(err)
	}
	source := checkpointFixtureSession(t, fixture, store)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := source.CaptureCheckpoint(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled capture = %v", err)
	}
	source.Client.Run.Lock()
	_, busy := source.CaptureCheckpoint(t.Context())
	source.Client.Run.Unlock()
	if !errors.Is(busy, ErrCheckpointBusy) {
		t.Fatalf("busy capture = %v", busy)
	}
	saved, err := source.CaptureCheckpoint(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	original := source.Client
	for _, refusal := range []struct {
		name   string
		commit func(*PreparedSession) error
	}{
		{"no save store", func(prepared *PreparedSession) error {
			_, err := prepared.Commit(t.Context(), source, nil)
			return err
		}},
		{"canceled", func(prepared *PreparedSession) error {
			_, err := prepared.Commit(canceled, source, store)
			return err
		}},
		{"busy", func(prepared *PreparedSession) error {
			source.Client.Run.Lock()
			defer source.Client.Run.Unlock()
			_, err := prepared.Commit(t.Context(), source, store)
			return err
		}},
	} {
		prepared, err := prepareSessionCheckpoint(source.Archive, source.archiveIdentity, saved, source.options)
		if err != nil {
			t.Fatal(err)
		}
		if err := refusal.commit(prepared); err == nil {
			t.Fatalf("%s: the load was accepted", refusal.name)
		}
		prepared.Discard()
		if source.Client != original || original.workersStopped {
			t.Fatalf("%s: the refused load changed the original session", refusal.name)
		}
		if data, _ := store.LoadSave("progress"); string(data) != "current" {
			t.Fatalf("%s: the refused load changed live saves", refusal.name)
		}
	}
	fixture.clock.Advance(30 * time.Millisecond)
	if ran, err := source.Client.ServiceThreads(t.Context(), 1); err != nil || ran != 1 {
		t.Fatalf("original stopped after refused load: %d, %v", ran, err)
	}
}

// A session with no save store cannot be captured: its slot would carry no
// save and a load would have nowhere to find one.
func TestSessionCheckpointRequiresASaveStore(t *testing.T) {
	fixture := newContinuationFixture(t, 1700000000, continuationFixtureOptions{})
	fixture.start(t)
	source := &Session{Archive: &Archive{JAR: &JAR{Client: fixture.client.image}}, Client: fixture.client,
		archiveIdentity: backend.SaveIdentity([]byte("authored checkpoint fixture")),
		options:         SessionOptions{MaxSteps: fixture.client.Core().MaxSteps(), Clock: fixture.clock}}
	if _, err := source.CaptureCheckpoint(t.Context()); err == nil {
		t.Fatal("a session without a save store was captured")
	}
}

func TestSessionCheckpointSubprocess(t *testing.T) {
	identity := backend.SaveIdentity([]byte("authored checkpoint fixture"))
	if path := os.Getenv("WFEATURE_SESSION_CHECKPOINT_FIXTURE"); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		saved, err := backend.DecodeCheckpoint(data, identity)
		if err != nil {
			t.Fatal(err)
		}
		var probe struct{ Address uint32 }
		if err := backend.DecodeCheckpointRecord(saved.Session, &probe); err != nil {
			t.Fatal(err)
		}
		fresh := newContinuationRestoreFixture(t, 1900000000, continuationFixtureOptions{Runnable: true})
		// The saves of the process that loads are its own: the slot carries none.
		store, err := backend.NewMemorySaveStore([]backend.SaveEntry{{Key: "progress", Data: []byte("written after the checkpoint")}})
		if err != nil {
			t.Fatal(err)
		}
		archive := &Archive{JAR: &JAR{Client: fresh.client.image}}
		prepared, err := prepareSessionCheckpoint(archive, identity, saved, SessionOptions{MaxSteps: fresh.client.Core().MaxSteps(), Clock: fresh.clock, SaveStore: store})
		if err != nil {
			t.Fatal(err)
		}
		defer prepared.Discard()
		restored, err := prepared.Commit(t.Context(), nil, store)
		if err != nil {
			t.Fatal(err)
		}
		defer restored.Client.StopThreads()
		for i := 0; i < 2; i++ {
			fresh.clock.Advance(30 * time.Millisecond)
			if ran, err := restored.Client.ServiceThreads(t.Context(), 1); err != nil || ran != 1 {
				t.Fatalf("fresh process slice = %d, %v", ran, err)
			}
		}
		data = readTestBytes(t, restored.Client, probe.Address, 16)
		if binary.LittleEndian.Uint32(data) != 1 || binary.LittleEndian.Uint32(data[4:]) != 42 || binary.LittleEndian.Uint32(data[12:]) != 2 || len(restored.Client.workers) != 0 {
			t.Fatalf("fresh process continuation differs: %x", data)
		}
		if content, _ := store.LoadSave("progress"); string(content) != "written after the checkpoint" {
			t.Fatalf("the fresh process's save reads %q after the load", content)
		}
		return
	}
	fixture := newContinuationFixture(t, 1700000000, continuationFixtureOptions{Runnable: true})
	fixture.start(t)
	store, err := backend.NewMemorySaveStore([]backend.SaveEntry{{Key: "progress", Data: []byte("saved in another process")}})
	if err != nil {
		t.Fatal(err)
	}
	source := checkpointFixtureSession(t, fixture, store)
	saved, err := source.CaptureCheckpoint(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	source.Client.StopThreads()
	saved.Session, err = backend.EncodeCheckpointRecord(struct{ Address uint32 }{fixture.probe})
	if err != nil {
		t.Fatal(err)
	}
	data, err := backend.EncodeCheckpoint(saved)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "session.checkpoint")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	program := os.Getenv("WFEATURE_CALL_CHECKPOINT_RESTORE_BINARY")
	if program == "" {
		program = os.Args[0]
	}
	process := exec.CommandContext(t.Context(), program, "-test.run=^TestSessionCheckpointSubprocess$", "-test.timeout=20s")
	process.Env = append(os.Environ(), "WFEATURE_SESSION_CHECKPOINT_FIXTURE="+path)
	if output, err := process.CombinedOutput(); err != nil {
		t.Fatalf("restore session process: %v\n%s", err, output)
	}
}

// TestCheckpointPrunesADroppedImageSurface covers a quick save taken between
// an Image being dropped and the next round pruning its surface. A surface
// whose owner Go has collected cannot be named in the record, and the capture
// refused the whole quick save over it; it now prunes what the next round
// would have pruned and goes ahead.
func TestCheckpointPrunesADroppedImageSurface(t *testing.T) {
	archive, err := testfixture.KTFCheckpointArchive()
	if err != nil {
		t.Fatal(err)
	}
	store, err := backend.NewMemorySaveStore(nil)
	if err != nil {
		t.Fatal(err)
	}
	session, err := StartSession(t.Context(), archive, SessionOptions{SaveStore: store})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	runtime := session.Client.runtime

	// Registered the way a mutable Image registers its framebuffer, and then
	// dropped by the title before any round ran.
	owner := func() weak.Pointer[jvm.Object] {
		handle, err := runtime.NewWIPICFramebufferRecord(4, 4)
		if err != nil {
			t.Fatal(err)
		}
		image := &jvm.Object{ClassName: "org/kwis/msp/lcdui/Image", Fields: map[string]jvm.Value{
			"guestFramebuffer:I": jvm.IntValue(int32(handle)),
		}}
		if runtime.imageSurfaces == nil {
			runtime.imageSurfaces = make(map[weak.Pointer[jvm.Object]]uint32)
		}
		pointer := weak.Make(image)
		runtime.imageSurfaces[pointer] = handle
		return pointer
	}()
	for range 3 {
		goruntime.GC()
	}
	if owner.Value() != nil {
		t.Skip("the dropped image was not collected")
	}

	if _, err := session.CaptureCheckpoint(t.Context()); err != nil {
		t.Fatalf("capture with a dropped image surface: %v", err)
	}
	if _, kept := runtime.imageSurfaces[owner]; kept {
		t.Fatal("the capture left the dropped image's surface registered")
	}
}

// A collection can run after the capture has pruned dead owners and before it
// records the frames and heap. An Image and Clip live at that boundary both
// belong in the slot, and ordinary rounds must still reclaim them afterwards.
func TestCheckpointRetainsWeakOwnersWhileCopyingTheClient(t *testing.T) {
	archive, err := testfixture.KTFCheckpointArchive()
	if err != nil {
		t.Fatal(err)
	}
	options := SessionOptions{SaveRoot: t.TempDir()}
	session, err := StartSession(t.Context(), archive, options)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	rt := session.Client.runtime
	value, err := runtimeImageCreateSized(rt, session.Client.vm, []jvm.Value{jvm.IntValue(2), jvm.IntValue(2)})
	if err != nil {
		t.Fatal(err)
	}
	image, _ := value.Reference()
	handle := rt.imageSurfaces[weak.Make(image)]
	clip := &jvm.Object{ClassName: "org/kwis/msp/media/Clip"}
	rt.clip(clip).Data = []byte("test sound")

	// Capturing a timed vibration reads its clock between pruning and heap
	// capture. Drop the fixture's last references and collect at that instant.
	now := time.Unix(1_700_000_000, 0)
	vibrator := &session.Client.Vibrator
	vibrator.SetClock(func() time.Time { return now })
	vibrator.Vibrate(50, 100)
	vibrator.SetClock(func() time.Time {
		goruntime.KeepAlive(image)
		goruntime.KeepAlive(clip)
		image, clip = nil, nil
		goruntime.GC()
		return now
	})
	slot, err := session.CaptureCheckpoint(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if image != nil || clip != nil {
		t.Fatal("capture missed the forced collection")
	}
	prepared, err := PrepareSessionCheckpoint(archive, slot, options)
	if err != nil {
		t.Fatal(err)
	}
	defer prepared.Discard()
	restored := prepared.session.Client.runtime
	if _, ok := restored.WIPICAllocations[handle]; !ok || len(restored.imageSurfaces) != 1 {
		t.Fatal("restored image lost its framebuffer or owner")
	}
	if len(restored.clips) != 1 {
		t.Fatal("restored clip lost its owner")
	}
	for _, state := range restored.clips {
		if string(state.Data) != "test sound" {
			t.Fatalf("restored clip holds %q", state.Data)
		}
	}
	goruntime.GC()
	rt.collectHostObjects()
	if _, retained := rt.WIPICAllocations[handle]; retained || len(rt.clips) != 0 {
		t.Fatal("capture kept the dropped resources alive")
	}
}

// A version 2 record, taken before the engine followed the handset's graphics
// context, restores a session that keeps the earlier record, because the
// contexts in its memory were written that way; the record is otherwise the
// same and loads whole. A version 3 record says which it holds, and an
// unknown layout or version is refused.
func TestSessionCheckpointKeepsTheGraphicsContextItWasTakenWith(t *testing.T) {
	fixture := newContinuationFixture(t, 1700000000, continuationFixtureOptions{Runnable: true})
	fixture.start(t)
	store := backend.NewDirectorySaveStore(filepath.Join(t.TempDir(), "owner"))
	source := checkpointFixtureSession(t, fixture, store)
	checkpoint, err := source.CaptureCheckpoint(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	record, err := decodeSessionCheckpoint(checkpoint.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	saved := record.Session
	if record.Version != 4 || saved.Version != sessionCheckpointVersion || saved.GraphicsContext != graphicsContextHandset {
		t.Fatalf("a new session's record is version %d with layout %d", saved.Version, saved.GraphicsContext)
	}
	earlier, err := backend.EncodeCheckpointRecord(sessionCheckpointStateV2{Version: 2, TimerLimit: saved.TimerLimit,
		DisableAuthentication: saved.DisableAuthentication, Client: saved.Client, Adapters: saved.Adapters})
	if err != nil {
		t.Fatal(err)
	}
	third, err := backend.EncodeCheckpointRecord(sessionCheckpointStateV3{Version: 3, TimerLimit: saved.TimerLimit,
		DisableAuthentication: saved.DisableAuthentication, Client: saved.Client, Adapters: saved.Adapters, GraphicsContext: saved.GraphicsContext})
	if err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		record []byte
		legacy bool
	}{"version 2": {earlier, true}, "version 3": {third, false}, "version 4": {checkpoint.Runtime, false}} {
		changed := checkpoint
		changed.Runtime = test.record
		prepared, err := prepareSessionCheckpoint(source.Archive, source.archiveIdentity, changed, source.options)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := prepared.session.Client.runtime.LegacyGraphicsContext; got != test.legacy {
			t.Errorf("%s: legacy graphics context %v", name, got)
		}
		prepared.Discard()
	}
	for name, mutate := range map[string]func(*sessionCheckpointState){
		"layout":  func(state *sessionCheckpointState) { state.GraphicsContext = graphicsContextHandset + 1 },
		"version": func(state *sessionCheckpointState) { state.Version++ },
	} {
		state := saved
		mutate(&state)
		record, err := backend.EncodeCheckpointRecord(state)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := decodeSessionCheckpoint(record); err == nil {
			t.Errorf("%s: an unknown record was read", name)
		}
	}
}

func TestSessionCheckpointKeepsTheVisibleUICTextField(t *testing.T) {
	fixture := newContinuationFixture(t, 1700000000, continuationFixtureOptions{Runnable: true})
	fixture.start(t)
	source := checkpointFixtureSession(t, fixture, backend.NewDirectorySaveStore(t.TempDir()))
	runtime := source.Client.runtime
	runtime.displayCards = append(runtime.displayCards, newWidget(jvm.ObjectClass))
	field := newUICField(t, runtime, 12)
	paintUICFields(t, runtime, field)
	edit, err := source.TextInput(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := edit.Commit(t.Context(), "sample"); err != nil {
		t.Fatal(err)
	}
	checkpoint, err := source.CaptureCheckpoint(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := prepareSessionCheckpoint(source.Archive, source.archiveIdentity, checkpoint, source.options)
	if err != nil {
		t.Fatal(err)
	}
	defer prepared.Discard()
	restored, err := prepared.session.TextInput(t.Context())
	if err != nil || restored.Text != "sample" || restored.MaxLength != 12 || restored.Append {
		t.Fatalf("restored UIC text = %+v, %v", restored, err)
	}
	if err := restored.Commit(t.Context(), "next"); err != nil {
		t.Fatal(err)
	}
	if got := uicCall(t, prepared.session.Client.runtime, 36, field); got != 4 {
		t.Fatalf("restored widget contains %d bytes", got)
	}
}

// A card can retain a Java key and forward it after the load, even to a
// component it has yet to create.
func TestSessionCheckpointKeepsJavaUICCarrier(t *testing.T) {
	fixture := newContinuationFixture(t, 1700000000, continuationFixtureOptions{Runnable: true})
	fixture.start(t)
	source := checkpointFixtureSession(t, fixture, backend.NewDirectorySaveStore(t.TempDir()))
	client := source.Client
	listener, _ := recordingInputMethodListener(t, client, "test/NameListener")
	card := newNameFieldCard(t, client, client.runtime, "test/NameCard", nil)
	card.handler = newGuestInputMethodHandler(t, client, client.runtime, textConstraintAny, listener)
	edit, err := source.TextInput(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := edit.Commit(t.Context(), "X"); err != nil {
		t.Fatal(err)
	}
	checkpoint, err := source.CaptureCheckpoint(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := prepareSessionCheckpoint(source.Archive, source.archiveIdentity, checkpoint, source.options)
	if err != nil {
		t.Fatal(err)
	}
	defer prepared.Discard()
	restored := prepared.session.Client.runtime
	field := newUICField(t, restored, 12)
	if got := uicCall(t, restored, 8, field, wipicrt.CInputPressed, '0', 0); got != 1 || len(restored.UICText(field).Text) != 0 {
		t.Fatalf("restored Java carrier typed %q, handled %d", restored.UICText(field).Text, got)
	}
}

func TestSessionCheckpointUICRegistrationsAndBounds(t *testing.T) {
	fixture := newContinuationFixture(t, 1700000000, continuationFixtureOptions{Runnable: true})
	fixture.start(t)
	source := checkpointFixtureSession(t, fixture, backend.NewDirectorySaveStore(t.TempDir()))
	rt := source.Client.runtime
	rt.displayCards = append(rt.displayCards, newWidget(jvm.ObjectClass))
	field := newUICField(t, rt, 12)
	screen, err := rt.WIPICGetScreenFramebuffer()
	if err != nil {
		t.Fatal(err)
	}
	surface, err := rt.ReadWIPICFramebuffer(screen)
	if err != nil {
		t.Fatal(err)
	}
	buffer, err := rt.Allocate(1)
	if err != nil {
		t.Fatal(err)
	}
	rt.RepaintServicing = true
	uicCall(t, rt, 37, field, 0, buffer, 1)
	if err := rt.FlushLCDRegion(surface, 10, 20, 5, 7); err != nil {
		t.Fatal(err)
	}
	rt.RepaintServicing = false
	const handler, callback, clientData = 0x101, 0x205, 0xdeadbeef
	uicCall(t, rt, 15, field, handler)
	uicCall(t, rt, 14, field, 4, callback, clientData)
	checkpoint, err := source.CaptureCheckpoint(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	record, err := decodeSessionCheckpoint(checkpoint.Runtime)
	if err != nil || record.Version != 6 {
		t.Fatalf("UIC checkpoint version %d: %v", record.Version, err)
	}
	base, err := backend.EncodeCheckpointRecord(record.Session)
	if err != nil {
		t.Fatal(err)
	}
	// The old wire record carries bits for the handler and change callback.
	legacy := fmt.Appendf(nil, `{"Version":5,"Session":%s,"UICText":{"LastHandle":%d,"Fields":[{"Handle":%d,"Field":{"Text":"","MaxBytes":12,"Enabled":true,"Revision":3,"CallbackMask":17,"Cycle":{"Key":0,"Mode":0,"Position":0,"Millis":0}}}]},"VisibleUICText":%d,"UICWidgetModes":true}`, base, field, field, field)
	for _, test := range []struct {
		name              string
		wire              []byte
		bounds            image.Rectangle
		handler, callback uint32
	}{
		{"current", checkpoint.Runtime, image.Rect(10, 20, 15, 27), handler, callback},
		{"mask only", legacy, image.Rectangle{}, 0, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			changed := checkpoint
			changed.Runtime = test.wire
			prepared, err := prepareSessionCheckpoint(source.Archive, source.archiveIdentity, changed, source.options)
			if err != nil {
				t.Fatal(err)
			}
			defer prepared.Discard()
			live, err := prepared.Commit(t.Context(), nil, source.Client.SaveStore)
			if err != nil {
				t.Fatal(err)
			}
			defer live.Close()
			// A new save of a mask-only registration still blocks the widget.
			resaved, err := live.CaptureCheckpoint(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			reloaded, err := prepareSessionCheckpoint(source.Archive, source.archiveIdentity, resaved, source.options)
			if err != nil {
				t.Fatal(err)
			}
			defer reloaded.Discard()
			restored := reloaded.session.Client.runtime
			if restored.uicText.visible != field || restored.uicText.bounds != test.bounds || restored.UICText(field).HostEditable() {
				t.Fatalf("restored field %d, bounds %v, mask %#x", restored.uicText.visible, restored.uicText.bounds, restored.UICText(field).CallbackMask)
			}
			if test.callback != 0 && restored.UICText(field).Callbacks[4].ClientData != clientData {
				t.Fatal("checkpoint lost callback client data")
			}
			if old := uicCall(t, restored, 15, field, 0); old != test.handler || restored.UICText(field).HostEditable() {
				t.Fatalf("removing handler returned %#x, mask %#x", old, restored.UICText(field).CallbackMask)
			}
			if old := uicCall(t, restored, 14, field, 4, 0x301, 42); old != test.callback {
				t.Fatalf("replacing change callback returned %#x", old)
			}
			if old := uicCall(t, restored, 14, field, 4, 0, 0); old != 0x301 || !restored.UICText(field).HostEditable() {
				t.Fatalf("removing last callback returned %#x, mask %#x", old, restored.UICText(field).CallbackMask)
			}
		})
	}
	for _, malformed := range [][]byte{
		bytes.Replace(checkpoint.Runtime, []byte(`"Version":6`), []byte(`"Version":5`), 1),
		bytes.Replace(legacy, []byte(`"Version":5`), []byte(`"Version":6`), 1),
	} {
		if _, err := decodeSessionCheckpoint(malformed); !errors.Is(err, backend.ErrCheckpointDamaged) {
			t.Fatalf("wrong UIC wire layout: %v", err)
		}
	}
	for _, mutate := range []func(*sessionCheckpointWithUIC){
		func(r *sessionCheckpointWithUIC) { r.VisibleUICText = 0 },
		func(r *sessionCheckpointWithUIC) { r.VisibleUICBounds.Min.X = -1 },
	} {
		bad := record
		mutate(&bad)
		changed := checkpoint
		changed.Runtime, err = backend.EncodeCheckpointRecord(bad)
		if err != nil {
			t.Fatal(err)
		}
		prepared, err := prepareSessionCheckpoint(source.Archive, source.archiveIdentity, changed, source.options)
		if prepared != nil {
			prepared.Discard()
		}
		if !errors.Is(err, backend.ErrCheckpointDamaged) {
			t.Fatalf("accepted invalid bounds %v on field %d: %v", bad.VisibleUICBounds, bad.VisibleUICText, err)
		}
	}
}

// The flush the Host holds and the title's repaint request since travel with
// a record, so a session saved between a whole-screen flush and the repaint
// presents that repaint after a load as it would have. A version 3 record
// restores holding no whole-screen flush, as it did before.
func TestSessionCheckpointCarriesTheWholeScreenFlush(t *testing.T) {
	fixture := newContinuationFixture(t, 1700000000, continuationFixtureOptions{Runnable: true})
	fixture.start(t)
	store := backend.NewDirectorySaveStore(filepath.Join(t.TempDir(), "owner"))
	source := checkpointFixtureSession(t, fixture, store)
	source.Client.WholeFrameFlush, source.Client.TitleRepaint = true, true
	checkpoint, err := source.CaptureCheckpoint(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := prepareSessionCheckpoint(source.Archive, source.archiveIdentity, checkpoint, source.options)
	if err != nil {
		t.Fatal(err)
	}
	if client := prepared.session.Client; !client.WholeFrameFlush || !client.TitleRepaint {
		t.Errorf("restored flags: whole %v, repaint %v", client.WholeFrameFlush, client.TitleRepaint)
	}
	prepared.Discard()

	record, err := decodeSessionCheckpoint(checkpoint.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	saved := record.Session
	third, err := backend.EncodeCheckpointRecord(sessionCheckpointStateV3{Version: 3, TimerLimit: saved.TimerLimit,
		DisableAuthentication: saved.DisableAuthentication, Client: saved.Client, Adapters: saved.Adapters, GraphicsContext: saved.GraphicsContext})
	if err != nil {
		t.Fatal(err)
	}
	earlier := checkpoint
	earlier.Runtime = third
	prepared, err = prepareSessionCheckpoint(source.Archive, source.archiveIdentity, earlier, source.options)
	if err != nil {
		t.Fatal(err)
	}
	if client := prepared.session.Client; client.WholeFrameFlush || client.TitleRepaint {
		t.Errorf("a version 3 record restored flags: whole %v, repaint %v", client.WholeFrameFlush, client.TitleRepaint)
	}
	prepared.Discard()
}

func TestSessionCheckpointKeepsDialogKeyOwnership(t *testing.T) {
	fixture := newContinuationFixture(t, 1700000000, continuationFixtureOptions{})
	store := backend.NewDirectorySaveStore(t.TempDir())
	s := checkpointFixtureSession(t, fixture, store)
	defer s.Close()
	installLabelDialogCard(t, s)
	if _, err := s.Client.ServicePaint(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.SendKey(t.Context(), KeyPressed, KeyFire); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.Client.runtime.GuestEventLoop = true
	saved, err := s.CaptureCheckpoint(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	p, err := prepareSessionCheckpoint(s.Archive, s.archiveIdentity, saved, s.options)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Discard()
	restored, err := p.Commit(t.Context(), s, store)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	rt := restored.Client.runtime
	n := len(rt.Events)
	for _, event := range []int32{KeyRepeated, KeyReleased, KeyPressed, KeyReleased} {
		if err := restored.SendKey(t.Context(), event, KeyFire); err != nil {
			t.Fatal(err)
		}
	}
	if len(rt.Events) != n+2 || rt.Events[n].Param1 != KeyPressed || rt.Events[n+1].Param1 != KeyReleased {
		t.Fatalf("card received key events %v", rt.Events[n:])
	}
}
