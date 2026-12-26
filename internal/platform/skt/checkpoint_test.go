package skt

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"testing"
	"time"

	"github.com/movingwoo/wfeature/internal/api/skvm"
	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/jvm"
)

//go:embed testdata/checkpoint.jar
var javaCheckpointJAR []byte

func TestRestoreFixedCanvasRebindsGraphicsAndBuffers(t *testing.T) {
	a, err := Open(javaCheckpointJAR)
	if err != nil {
		t.Fatal(err)
	}
	r, err := newRuntime(a, Options{Framebuffer: newTestFramebuffer(t, 240, 320)})
	if err != nil {
		t.Fatal(err)
	}
	defer r.VM.Close()
	class := a.MainClass.Name
	for name, value := range map[string]int32{"X": 32, "Y": 71, "cY": 222} {
		if err := r.VM.SetStaticFieldValue(class, name, "I", jvm.IntValue(value)); err != nil {
			t.Fatal(err)
		}
	}
	r.screenGraphics(paintRect{maxX: 176, maxY: 222})
	g := r.screenGraphicsContext
	g.translateX, g.translateY = 32, 71
	r.refreshFrame = make([]byte, len(r.frameRGBA))
	r.checkpointSurface.rgba = make([]byte, len(r.frameRGBA))
	start := (71*240 + 32) * 4
	r.frameRGBA[start], r.refreshFrame[start], r.checkpointSurface.rgba[start] = 1, 2, 3
	if err := r.restoreFixedCanvas(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		class, name string
		want        int32
	}{
		{class, "X", 0}, {class, "Y", 0}, {class, "cY", 178},
		{skvm.XDisplayClass, "width", 176}, {skvm.XDisplayClass, "height2", 178},
	} {
		if v, ok := r.VM.StaticFieldValue(tc.class, tc.name, "I"); !ok || v != jvm.IntValue(tc.want) {
			t.Errorf("%s.%s = %v, want %d", tc.class, tc.name, v, tc.want)
		}
	}
	if g.width != 176 || g.height != 178 || g.translateX != 0 || g.translateY != 0 || g.deviceClip != (paintRect{maxX: 176, maxY: 178}) || &g.pixels[0] != &r.frameRGBA[0] {
		t.Fatal("screen graphics lost its handset or backing storage")
	}
	for i, b := range [][]byte{g.pixels, r.refreshFrame, r.checkpointSurface.rgba} {
		if len(b) != 176*178*4 || b[0] != byte(i+1) {
			t.Fatalf("screen plane %d was not preserved", i)
		}
	}
}

func TestRestoreBoardCanvasRecomputesCachedGeometry(t *testing.T) {
	vm := jvm.New(nil, jvm.Options{})
	defer vm.Close()
	origin, err := vm.NewArray(jvm.Type{Kind: jvm.TypeInt}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := jvm.SetArrayRange(origin, 0, []jvm.Value{jvm.IntValue(-302), jvm.IntValue(-238)}); err != nil {
		t.Fatal(err)
	}
	canvas := &jvm.Object{ClassName: "b"}
	canvas.SetFieldValue("b.k:[I", jvm.ReferenceValue(origin))
	for name, value := range map[string]int32{"j": 240, "k": 320, "h": 120, "i": 160, "N": 33, "S": 1} {
		canvas.SetFieldValue("b."+name+":I", jvm.IntValue(value))
	}
	if err := restoreBoardCanvas(canvas, 176, 220); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]int32{"j": 176, "k": 220, "h": 88, "i": 110, "N": 23, "S": 0} {
		if got, ok := canvas.FieldValue("b." + name + ":I"); !ok || got != jvm.IntValue(want) {
			t.Errorf("field %s = %v, want %d", name, got, want)
		}
	}
	if got, err := jvm.ArrayRange(origin, 0, 2); err != nil || got[0] != jvm.IntValue(-334) || got[1] != jvm.IntValue(-288) {
		t.Fatalf("board origin = %v, %v", got, err)
	}
}

func checkpointJavaInt(t *testing.T, runtime *Runtime, field string) int32 {
	t.Helper()
	value, err := runtime.VM.StaticField("CheckpointMIDlet", field, "I")
	if err != nil {
		t.Fatal(err)
	}
	n, err := value.Int32()
	if err != nil {
		t.Fatal(err)
	}
	return n
}
func startJavaCheckpoint(t *testing.T, store backend.SaveStore) *Runtime {
	t.Helper()
	archive, err := Open(javaCheckpointJAR)
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := Start(archive, Options{Framebuffer: newTestFramebuffer(t, 32, 24), SaveStore: store, Speed: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { runtime.transition("test cleanup", StateDestroyed) })
	deadline := time.Now().Add(time.Second)
	for checkpointJavaInt(t, runtime, "before") != 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if checkpointJavaInt(t, runtime, "before") != 1 || checkpointJavaInt(t, runtime, "value") != 0 {
		t.Fatal("fixture did not initialize")
	}
	return runtime
}

func TestJavaCheckpointRestoresWorkersOverCurrentSaves(t *testing.T) {
	store, _ := backend.NewMemorySaveStore(nil)
	runtime := startJavaCheckpoint(t, store)
	saved, err := runtime.CaptureCheckpointWithSession(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if data, ok := store.LoadSave("fs/checkpoint"); !ok || !bytes.Equal(data, []byte{1, 2, 3}) {
		t.Fatalf("pending file was not flushed: %v", data)
	}
	prepared, err := PrepareJavaCheckpoint(javaCheckpointJAR, saved, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer prepared.Discard()
	if calls, _ := prepared.PreparationStoreCalls(); calls != 0 {
		t.Fatal("detached validation accessed saves")
	}
	if err = store.StoreSave("rms/checkpoint", backend.EncodeSaveRecords([][]byte{{9}})); err != nil {
		t.Fatal(err)
	}
	if err = store.StoreSave("fs/checkpoint", []byte{9, 8, 7}); err != nil {
		t.Fatal(err)
	}
	restored, err := prepared.Commit(t.Context(), runtime, store, newTestFramebuffer(t, 32, 24), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.transition("test cleanup", StateDestroyed)
	if checkpointJavaInt(t, restored, "starts") != 1 || checkpointJavaInt(t, restored, "destroys") != 0 || checkpointJavaInt(t, restored, "before") != 1 || checkpointJavaInt(t, restored, "after") != 0 {
		t.Fatal("restoration replayed startup, shutdown or worker prefix")
	}
	fileValue, _ := restored.VM.StaticField("CheckpointMIDlet", "file", "Lcom/xce/io/XFile;")
	fileObject, _ := fileValue.Reference()
	if fileObject.Native.(*xFileData).cursor != 3 {
		t.Fatal("file cursor was not restored")
	}
	if _, err = restored.VM.InvokeStatic("CheckpointMIDlet", "readCurrent", "()V"); err != nil {
		t.Fatal(err)
	}
	if got := checkpointJavaInt(t, restored, "readValue"); got != 909 {
		t.Fatalf("restored caches read %d, want current RMS/file 909", got)
	}
	threadValue, _ := restored.VM.StaticField("CheckpointMIDlet", "worker", "Ljava/lang/Thread;")
	thread, _ := threadValue.Reference()
	if _, err = restored.VM.InvokeVirtual(thread, "interrupt", "()V"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for checkpointJavaInt(t, restored, "after") != 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if checkpointJavaInt(t, restored, "before") != 1 || checkpointJavaInt(t, restored, "after") != 1 {
		t.Fatal("restored sleep did not complete exactly once")
	}
	if _, err = restored.VM.InvokeStatic("CheckpointMIDlet", "writeCurrent", "(I)V", jvm.IntValue(6)); err != nil {
		t.Fatal(err)
	}
	if _, err = restored.CaptureCheckpointWithSession(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if data, _ := store.LoadSave("fs/checkpoint"); !bytes.Equal(data, []byte{6, 8, 7}) {
		t.Fatalf("continued write did not use current file: %v", data)
	}
}

type javaCheckpointFailStore struct {
	*backend.MemorySaveStore
	failRead, failWrite bool
	reads, writes       int
}

func (s *javaCheckpointFailStore) ReadSave(key string) ([]byte, bool, error) {
	s.reads++
	if s.failRead {
		return nil, false, errors.New("test read refusal")
	}
	data, ok := s.LoadSave(key)
	return data, ok, nil
}
func (s *javaCheckpointFailStore) StoreSave(key string, data []byte) error {
	s.writes++
	if s.failWrite {
		return errors.New("test write refusal")
	}
	return s.MemorySaveStore.StoreSave(key, data)
}

func TestJavaCheckpointFailedStorageKeepsSourceAndIssuedWrites(t *testing.T) {
	memory, _ := backend.NewMemorySaveStore(nil)
	store := &javaCheckpointFailStore{MemorySaveStore: memory}
	runtime := startJavaCheckpoint(t, store)
	saved, err := runtime.CaptureCheckpointWithSession(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	store.failWrite = true
	if _, err = runtime.VM.InvokeStatic("CheckpointMIDlet", "writeCurrent", "(I)V", jvm.IntValue(4)); err != nil {
		t.Fatal(err)
	}
	if _, err = runtime.CaptureCheckpointWithSession(t.Context(), nil); !errors.Is(err, backend.ErrCheckpointSaveWrite) {
		t.Fatalf("capture write failure: %v", err)
	}
	if runtime.State() != StateActive || len(runtime.pendingSaves) == 0 {
		t.Fatal("failed capture discarded source or pending writes")
	}
	prepared, err := PrepareJavaCheckpoint(javaCheckpointJAR, saved, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer prepared.Discard()
	store.failRead = true
	writes := store.writes
	if _, err = prepared.Commit(t.Context(), runtime, store, newTestFramebuffer(t, 32, 24), nil); !errors.Is(err, backend.ErrCheckpointSaveRead) {
		t.Fatalf("load read failure: %v", err)
	}
	if runtime.State() != StateActive || store.writes != writes {
		t.Fatal("failed read displaced source or attempted writes")
	}
	store.failRead = false
	if _, err = prepared.Commit(t.Context(), runtime, store, newTestFramebuffer(t, 32, 24), nil); !errors.Is(err, backend.ErrCheckpointSaveWrite) {
		t.Fatalf("load write failure: %v", err)
	}
	store.failWrite = false
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = prepared.Commit(canceled, runtime, store, newTestFramebuffer(t, 32, 24), nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	restored, err := prepared.Commit(t.Context(), runtime, store, newTestFramebuffer(t, 32, 24), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.transition("test cleanup", StateDestroyed)
	if _, err = restored.VM.InvokeStatic("CheckpointMIDlet", "readCurrent", "()V"); err != nil {
		t.Fatal(err)
	}
	if checkpointJavaInt(t, restored, "readValue") != 404 {
		t.Fatal("load lost the source's already-issued writes")
	}
}
