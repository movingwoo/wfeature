package skt

import (
	"context"
	_ "embed"
	"testing"
	"time"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/jvm"
)

func TestMapWorkerIdle(t *testing.T) {
	canvas := &jvm.Object{ClassName: "d"}
	fields := map[string]int32{"d.an:B": 5, "d.ez:Z": 0, "d.gi:Z": 0, "d.ga:I": 0, "d.f5:B": 0}
	for key, value := range fields {
		canvas.SetFieldValue(key, jvm.IntValue(value))
	}
	if !mapWorkerIdle(&jvm.YieldObservation{}, canvas, 3) {
		t.Fatal("stationary map did not qualify")
	}
	for key, value := range fields {
		canvas.SetFieldValue(key, jvm.IntValue(value+1))
		if mapWorkerIdle(&jvm.YieldObservation{}, canvas, 3) {
			t.Fatalf("accepted changed %s", key)
		}
		canvas.SetFieldValue(key, jvm.IntValue(value))
	}
	if mapWorkerIdle(&jvm.YieldObservation{}, canvas, 0) || mapWorkerIdle(&jvm.YieldObservation{}, nil, 3) {
		t.Fatal("accepted a different yield site or missing canvas")
	}
	partial := &jvm.Object{ClassName: "d"}
	partial.SetFieldValue("d.an:B", jvm.IntValue(5))
	if mapWorkerIdle(&jvm.YieldObservation{}, partial, 3) {
		t.Fatal("accepted uninitialized canvas fields")
	}
	canvas.SetFieldValue("d.ga:I", jvm.LongValue(0))
	if mapWorkerIdle(&jvm.YieldObservation{}, canvas, 3) {
		t.Fatal("accepted a mistyped frame counter")
	}
}

func TestSaveListWorkerIdle(t *testing.T) {
	vm := jvm.New(nil, jvm.Options{})
	defer vm.Close()
	canvas := &jvm.Object{ClassName: "e"}
	model := &jvm.Object{ClassName: "b"}
	panel := &jvm.Object{ClassName: "q"}
	dialog := &jvm.Object{ClassName: "i"}
	fields := map[*jvm.Object]map[string]int32{
		canvas: {"e.N:I": 11, "e.h:Z": 0, "e.an:I": 0, "e.aj:I": -1, "e.z:Z": 0},
		model:  {"b.bN:B": 50},
		panel:  {"q.O:I": -100, "q.F:I": -100, "q.n:I": 4, "q.B:Z": 0, "q.Q:I": 10000, "q.t:B": 1, "q.D:Z": 0, "q.H:I": 0, "q.K:Z": 1},
		dialog: {"i.s:Z": 0},
	}
	for owner, group := range fields {
		for key, value := range group {
			owner.SetFieldValue(key, jvm.IntValue(value))
		}
	}
	regions, err := vm.NewArray(jvm.Type{Kind: jvm.TypeReference, ClassName: "x"}, 10)
	if err != nil {
		t.Fatal(err)
	}
	var rects [10]*jvm.Object
	for i := range rects {
		r := &jvm.Object{ClassName: "x"}
		for _, k := range []string{"x.a:I", "x.d:I", "x.c:I", "x.b:I"} {
			r.SetFieldValue(k, jvm.IntValue(0))
		}
		if err := jvm.SetArrayElement(regions, i, jvm.ReferenceValue(r)); err != nil {
			t.Fatal(err)
		}
		rects[i] = r
	}
	links := map[*jvm.Object]map[string]*jvm.Object{
		canvas: {"e.c:Lb;": model},
		model:  {"b.t:Le;": canvas, "b.ai:Lq;": panel, "b.bn:Li;": dialog},
		panel:  {"q.f:Lb;": model, "q.M:[Lx;": regions},
	}
	for owner, group := range links {
		for key, target := range group {
			owner.SetFieldValue(key, jvm.ReferenceValue(target))
		}
	}
	idle := func() bool { return saveListWorkerIdle(&jvm.YieldObservation{}, canvas, 22) }
	if !idle() {
		t.Fatal("saturated save list with empty rectangles did not qualify")
	}
	for owner, group := range fields {
		for key, want := range group {
			owner.SetFieldValue(key, jvm.IntValue(want-1))
			if idle() {
				t.Fatalf("accepted changed %s", key)
			}
			owner.SetFieldValue(key, jvm.IntValue(want))
		}
	}
	for owner, group := range links {
		for key, target := range group {
			owner.SetFieldValue(key, jvm.ReferenceValue(nil))
			if idle() {
				t.Fatalf("accepted missing %s", key)
			}
			owner.SetFieldValue(key, jvm.ReferenceValue(target))
		}
	}
	for i, r := range rects {
		for _, key := range []string{"x.a:I", "x.d:I", "x.c:I", "x.b:I"} {
			r.SetFieldValue(key, jvm.IntValue(1))
			if idle() {
				t.Fatalf("accepted dirty region %d field %s", i, key)
			}
			r.SetFieldValue(key, jvm.IntValue(0))
		}
	}
	if err := jvm.SetArrayElement(regions, 9, jvm.ReferenceValue(nil)); err != nil {
		t.Fatal(err)
	}
	if idle() {
		t.Fatal("accepted missing rectangle")
	}
	if err := jvm.SetArrayElement(regions, 9, jvm.ReferenceValue(rects[9])); err != nil {
		t.Fatal(err)
	}
	if !idle() || saveListWorkerIdle(&jvm.YieldObservation{}, canvas, 32) {
		t.Fatal("wrong frame-clock branch qualified")
	}
	panel.SetFieldValue("q.f:Lb;", jvm.ReferenceValue(&jvm.Object{ClassName: "b"}))
	if idle() {
		t.Fatal("accepted a different model behind the panel")
	}
	panel.SetFieldValue("q.f:Lb;", jvm.ReferenceValue(model))
	for _, length := range []int32{9, 11} {
		other, err := vm.NewArray(jvm.Type{Kind: jvm.TypeReference, ClassName: "x"}, length)
		if err != nil {
			t.Fatal(err)
		}
		panel.SetFieldValue("q.M:[Lx;", jvm.ReferenceValue(other))
		if idle() {
			t.Fatalf("accepted %d regions", length)
		}
	}
	panel.SetFieldValue("q.M:[Lx;", jvm.ReferenceValue(&jvm.Object{ClassName: "[Lx;"}))
	if idle() {
		t.Fatal("accepted a reference with no array storage")
	}
}

//go:embed testdata/idle-yield.jar
var idleYieldJAR []byte

func TestWorkerIdleJARPaintsAfterRestoredInput(t *testing.T) {
	archive, err := Open(idleYieldJAR)
	if err != nil {
		t.Fatal(err)
	}
	store, err := backend.NewMemorySaveStore(nil)
	if err != nil {
		t.Fatal(err)
	}
	screen := newTestFramebuffer(t, 32, 24)
	options := Options{SaveStore: store, Framebuffer: screen}
	matched := make(chan struct{}, 1)
	options.JVM.WorkerIdle = func(read *jvm.YieldObservation, object *jvm.Object, _ int) bool {
		gate, ok := read.Field(object, "IdleYieldMIDlet$Screen.key:I")
		if !ok || gate != jvm.IntValue(0) {
			return false
		}
		select {
		case matched <- struct{}{}:
		default:
		}
		return true
	}
	running, err := Start(archive, options)
	if err != nil {
		t.Fatal(err)
	}
	defer running.VM.Close()
	select {
	case <-matched:
	case <-time.After(2 * time.Second):
		t.Fatal("MIDlet worker did not reach the yield")
	}
	if err = running.RunPending(); err != nil {
		t.Fatal(err)
	}
	frame, _ := screen.Snapshot()
	assertRGBAPixel(t, frame, 0, 0, []byte{0x12, 0x34, 0x56, 255})
	if err = running.Pause(); err != nil {
		t.Fatal(err)
	}
	if err = running.Resume(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	saved, err := running.CaptureCheckpointWithSession(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := PrepareJavaCheckpoint(idleYieldJAR, saved, options)
	if err != nil {
		t.Fatal(err)
	}
	defer prepared.Discard()
	restored, err := prepared.Commit(ctx, running, store, screen, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.VM.Close()
	if err = restored.SendKey(KeyPressed, KeyCodeFire); err != nil {
		t.Fatal(err)
	}
	if err = restored.SendKey(KeyReleased, KeyCodeFire); err != nil {
		t.Fatal(err)
	}
	for {
		if err = restored.RunPending(); err != nil {
			t.Fatal(err)
		}
		frame, _ = screen.Snapshot()
		if len(frame.RGBA) >= 4 && frame.RGBA[0] == 0x98 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("restored worker did not repaint for the key")
		case <-time.After(time.Millisecond):
		}
	}
	assertRGBAPixel(t, frame, 0, 0, []byte{0x98, 0x76, byte(KeyCodeFire), 255})
	starts, err := restored.VM.StaticField("IdleYieldMIDlet", "starts", "I")
	if err != nil || starts != jvm.IntValue(1) {
		t.Fatalf("starts = %v, %v", starts, err)
	}
}
