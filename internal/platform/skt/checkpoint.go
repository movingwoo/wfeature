package skt

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/movingwoo/wfeature/internal/api/skvm"
	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/jvm"
	"github.com/movingwoo/wfeature/internal/platform/compatibility"
)

type javaCheckpointState struct {
	Version   uint32
	Speed     float64
	Instant   int64
	Elapsed   time.Duration
	Platform  javaPlatformState
	Threads   jvm.ThreadCheckpointState
	Frame     backend.Frame
	Presents  uint64
	Audio     backend.AudioState
	Vibration backend.VibrationState
}

func (runtime *Runtime) CanCheckpoint() bool {
	if runtime == nil || runtime.Archive == nil || runtime.Archive.identity == ([32]byte{}) {
		return false
	}
	state := runtime.State()
	return state == StateActive || state == StatePaused
}

// parkCheckpoint excludes Host callbacks first, then parks every guest worker.
// Unsupported native callbacks are a bounded refusal, never a partial snapshot.
func (runtime *Runtime) parkCheckpoint(ctx context.Context) (*jvm.ParkedThreads, func(), error) {
	if !runtime.dispatchMu.TryLock() {
		return nil, nil, fmt.Errorf("SKT checkpoint Host dispatch is busy")
	}
	unlock := runtime.dispatchMu.Unlock
	if !runtime.CanCheckpoint() || runtime.saveStoreBoundary() == nil || runtime.now != nil {
		unlock()
		return nil, nil, fmt.Errorf("SKT checkpoint requires a running archive, save store and guest clock")
	}
	if runtime.cheat != nil && (runtime.cheat.Freezes().Len() != 0 || len(runtime.cheat.Patches()) != 0) {
		unlock()
		return nil, nil, fmt.Errorf("SKT checkpoint has active cheat freezes or patches")
	}
	bounded, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	parked, err := runtime.VM.PauseThreads(bounded)
	if err != nil {
		unlock()
		return nil, nil, fmt.Errorf("SKT checkpoint worker barrier: %w", err)
	}
	return parked, func() { parked.Resume(); unlock() }, nil
}

func (runtime *Runtime) captureJavaState(parked *jvm.ParkedThreads) (javaCheckpointState, *checkpointHeap, error) {
	now, instant := time.Now(), runtime.pace.Now()
	heap := newCheckpointHeap(runtime, now)
	heap.guestNow = instant
	saved := javaCheckpointState{Version: 1, Speed: runtime.Speed(), Instant: instant.UnixNano(), Elapsed: instant.Sub(runtime.paceStart)}
	platform, roots, err := runtime.capturePlatformState(heap)
	if err != nil {
		return saved, heap, err
	}
	saved.Platform = platform
	if saved.Threads, err = parked.CaptureState(roots, heap.codec()); err != nil {
		return saved, heap, err
	}
	if saved.Audio, err = runtime.audioTimeline().CaptureStateAt(now); err != nil {
		return saved, heap, err
	}
	if saved.Vibration, err = runtime.vibrator.CaptureState(); err != nil {
		return saved, heap, err
	}
	saved.Frame, saved.Presents = runtime.checkpointSurface.snapshot()
	return saved, heap, saved.validate()
}

func (saved javaCheckpointState) validate() error {
	w, h := saved.Platform.dimensions()
	length, err := backend.RGBAByteLength(w, h)
	if err != nil {
		return err
	}
	if saved.Version != 1 || math.IsNaN(saved.Speed) || math.IsInf(saved.Speed, 0) || saved.Speed < 0.1 || saved.Speed > 16 ||
		saved.Elapsed < 0 || saved.Elapsed > 100*365*24*time.Hour || saved.Instant < 0 ||
		saved.Frame.Width != w || saved.Frame.Height != h || saved.Presents == 0 && len(saved.Frame.RGBA) != 0 || saved.Presents != 0 && len(saved.Frame.RGBA) != length {
		return fmt.Errorf("SKT checkpoint has invalid settings, clock or presentation")
	}
	if err := validateCheckpointAudio(saved.Audio, saved.Elapsed); err != nil {
		return err
	}
	return saved.Vibration.Validate()
}

// Both Java and SGS retain the shared Audio cursor and catch-up limits.
func validateCheckpointAudio(audio backend.AudioState, elapsed time.Duration) error {
	for _, sound := range audio.Sounds {
		if sound.StartedAt > elapsed {
			return fmt.Errorf("SKT checkpoint sound clock is invalid")
		}
	}
	if err := backend.ValidateAudioCatchup(audio, elapsed); err != nil {
		return fmt.Errorf("SKT checkpoint: %w", err)
	}
	return nil
}

// CaptureCheckpointWithSession serializes at one Host/worker barrier. Ordinary
// save bytes never enter the record: only already-issued writes are flushed.
func (runtime *Runtime) CaptureCheckpointWithSession(ctx context.Context, captureSession func() ([]byte, error)) (backend.Checkpoint, error) {
	parked, release, err := runtime.parkCheckpoint(ctx)
	if err != nil {
		return backend.Checkpoint{}, err
	}
	defer release()
	instant := runtime.pace.Now()
	defer runtime.pace.Rebase(instant)
	saved, _, err := runtime.captureJavaState(parked)
	if err != nil {
		return backend.Checkpoint{}, err
	}
	var shared []byte
	if captureSession != nil {
		if shared, err = captureSession(); err != nil {
			return backend.Checkpoint{}, err
		}
	}
	data, err := backend.EncodeCheckpointRecord(saved)
	if err != nil {
		return backend.Checkpoint{}, err
	}
	if _, err = runtime.flushCheckpointSaves(ctx); err != nil {
		return backend.Checkpoint{}, err
	}
	if err = ctx.Err(); err != nil {
		return backend.Checkpoint{}, err
	}
	return backend.Checkpoint{Identity: runtime.Archive.identity, Variant: runtime.Archive.midpCheckpointVariant(), Session: shared, Runtime: data}, nil
}

func (archive *Archive) midpCheckpointVariant() uint16 {
	if archive.Descriptor.EZJava {
		return backend.CheckpointLGTEZJava
	}
	return backend.CheckpointSKTJava
}

type PreparedJavaSession struct {
	runtime     *Runtime
	threads     *jvm.PreparedThreads
	heap        *checkpointHeap
	saved       javaCheckpointState
	placeholder *backend.DetachedSaveStore
}

func (p *PreparedJavaSession) Speed() float64 { return p.runtime.Speed() }
func (p *PreparedJavaSession) Paused() bool   { return p.runtime.State() == StatePaused }

// SuspendWorkers restores a Host pause before the first worker can run.
// The MIDlet's own lifecycle state is independent of page visibility.
func (p *PreparedJavaSession) SuspendWorkers() { p.runtime.suspendWorkers(0) }

func (p *PreparedJavaSession) Frame() (backend.Frame, uint64) {
	return p.runtime.checkpointSurface.snapshot()
}
func (p *PreparedJavaSession) PreparationStoreCalls() (int, string) {
	return p.placeholder.Calls(), p.placeholder.FirstCall()
}
func (p *PreparedJavaSession) Discard() {
	if p != nil && p.runtime != nil {
		if p.threads != nil {
			p.threads.Discard()
		}
		p.runtime.VM.Close()
		p.runtime = nil
	}
}

// PrepareJavaCheckpoint restores detached objects and continuations. It never
// runs a constructor, class initializer, lifecycle callback or save operation.
func PrepareJavaCheckpoint(archive []byte, checkpoint backend.Checkpoint, options Options) (*PreparedJavaSession, error) {
	if checkpoint.Identity != backend.SaveIdentity(archive) {
		return nil, backend.ErrCheckpointIdentity
	}
	if checkpoint.Variant != backend.CheckpointSKTJava && checkpoint.Variant != backend.CheckpointLGTEZJava {
		return nil, backend.ErrCheckpointVersion
	}
	var saved javaCheckpointState
	if err := backend.DecodeCheckpointRecord(checkpoint.Runtime, &saved); err != nil {
		return nil, err
	}
	if err := saved.validate(); err != nil {
		return nil, err
	}
	opened, err := Open(archive)
	if err != nil {
		return nil, err
	}
	if opened.Script != nil || opened.midpCheckpointVariant() != checkpoint.Variant {
		return nil, backend.ErrCheckpointVersion
	}
	w, h := saved.Platform.dimensions()
	options.Framebuffer = &javaCheckpointFramebuffer{width: w, height: h}
	placeholder := backend.NewDetachedSaveStore()
	options.SaveStore, options.Speed = placeholder, saved.Speed
	runtime, err := newRuntime(opened, options)
	if err != nil {
		if runtime != nil {
			runtime.VM.Close()
		}
		return nil, err
	}
	p := &PreparedJavaSession{runtime: runtime, saved: saved, placeholder: placeholder}
	success := false
	defer func() {
		if !success {
			p.Discard()
		}
	}()
	if saved.Platform.Jlet != runtime.jlet || saved.Platform.LegacyClip != runtime.legacyClip || saved.Platform.ResumeWithoutStart != runtime.resumeWithoutStart || saved.Platform.Authentication != runtime.authentication {
		return nil, fmt.Errorf("SKT checkpoint platform policy differs from its archive")
	}
	if runtime.authentication == backend.AuthenticationGuestManaged && saved.Platform.SubscriberNumber != runtime.subscriberNumber {
		return nil, fmt.Errorf("SKT checkpoint belongs to another handset: %w", backend.ErrCheckpointIdentity)
	}
	if err = saved.Platform.restoreBuffers(runtime); err != nil {
		return nil, err
	}
	instant := time.Unix(0, saved.Instant)
	runtime.pace.Rebase(instant)
	runtime.paceStart = instant.Add(-saved.Elapsed)
	if runtime.audio, err = backend.NewAudioFromState(saved.Audio, nil); err != nil {
		return nil, err
	}
	runtime.audio.SetLogger(runtime.logger)
	if err = runtime.audio.RebasePlaybackClock(saved.Elapsed, saved.Speed); err != nil {
		return nil, err
	}
	heap := newCheckpointHeap(runtime, time.Now())
	heap.guestNow = instant
	heap.audio = make(map[backend.AudioHandle]backend.AudioSoundState, len(saved.Audio.Sounds))
	for _, sound := range saved.Audio.Sounds {
		heap.audio[sound.Handle] = sound
	}
	p.heap = heap
	var roots []*jvm.Object
	if p.threads, roots, err = runtime.VM.PrepareThreadCheckpoint(saved.Threads, heap.codec()); err != nil {
		return nil, err
	}
	if err = heap.finish(); err != nil {
		return nil, err
	}
	if err = runtime.restorePlatformState(saved.Platform, roots, heap); err != nil {
		return nil, err
	}
	for _, player := range heap.players {
		if player.state != playerClosed {
			object := runtime.mediaPlayers[player.handle]
			if object == nil || object.Native != player {
				return nil, fmt.Errorf("SKT checkpoint open Player is missing from its registry")
			}
		}
	}
	if runtime.rmsState == nil && len(heap.stores) != 0 {
		return nil, fmt.Errorf("SKT checkpoint RMS handles have no platform cache")
	}
	runtime.checkpointSurface.output = nil
	runtime.checkpointSurface.rgba = append([]byte(nil), saved.Frame.RGBA...)
	runtime.checkpointSurface.presents = saved.Presents
	if err = runtime.vibrator.RestoreState(saved.Vibration); err != nil {
		return nil, err
	}
	success = true
	return p, nil
}

// ApplyAutomaticScreen moves an older 240x320 checkpoint to its fixed
// handset after validation, while the restored workers are still parked.
func (p *PreparedJavaSession) ApplyAutomaticScreen() error {
	r := p.runtime
	if r.frameWidth != 240 || r.frameHeight != 320 || r.Archive.MainClass == nil {
		return nil
	}
	digest := r.Archive.clipCodeDigest()
	switch {
	case compatibility.HasFix("skt", compatibility.JavaClassSet, digest, compatibility.SKTDisplay176x178):
		return r.restoreFixedCanvas()
	case compatibility.HasFix("skt", compatibility.JavaClassSet, digest, compatibility.SKTDisplay176x220):
		const w, h = 176, 220
		for _, canvas := range []*jvm.Object{r.currentDisplayable, r.pendingDisplayable} {
			if err := restoreBoardCanvas(canvas, w, h); err != nil {
				return err
			}
		}
		return r.restoreHandset(w, h)
	}
	return nil
}

// This class set caches the LCD, center, board origin and wide layout flag
// in its Canvas constructor. Its 10-pixel paint bands index a 32-color table.
// Keeping the 33 bands from a 320-row display overruns it on every paint.
func restoreBoardCanvas(canvas *jvm.Object, w, h int32) error {
	if canvas == nil || canvas.ClassName != "b" {
		return nil
	}
	field, _ := canvas.FieldValue("b.k:[I")
	origin, err := field.Reference()
	if err != nil || origin == nil || origin.ClassName != "[I" {
		return fmt.Errorf("SKT checkpoint board origin is missing")
	}
	x, y := w/2, h/2
	if err := jvm.SetArrayRange(origin, 0, []jvm.Value{jvm.IntValue(x - 372 - 50), jvm.IntValue(y - 373 - 25)}); err != nil {
		return fmt.Errorf("SKT checkpoint board origin: %w", err)
	}
	canvas.SetFieldValue("b.j:I", jvm.IntValue(w))
	canvas.SetFieldValue("b.k:I", jvm.IntValue(h))
	canvas.SetFieldValue("b.h:I", jvm.IntValue(x))
	canvas.SetFieldValue("b.i:I", jvm.IntValue(y))
	canvas.SetFieldValue("b.N:I", jvm.IntValue(h/10+1))
	canvas.SetFieldValue("b.S:I", jvm.IntValue(0))
	return nil
}

// The Canvas cached its translation and clipping height in its initializer.
// Cropping the old LCD alone would keep clipping every subsequent paint.
func (r *Runtime) restoreFixedCanvas() error {
	const w, h = 176, 178
	const x, y = (240 - w) / 2, (320 - h) / 2
	type field struct {
		name  string
		value int32
	}
	for _, class := range r.VM.LoadedClasses() {
		offsetX, _ := r.VM.StaticFieldValue(class, "X", "I")
		offsetY, _ := r.VM.StaticFieldValue(class, "Y", "I")
		height, _ := r.VM.StaticFieldValue(class, "cY", "I")
		if offsetX != jvm.IntValue(x) || offsetY != jvm.IntValue(y) || height != jvm.IntValue(222) {
			continue
		}
		for _, f := range []field{{"X", 0}, {"Y", 0}, {"cY", h}} {
			if err := r.VM.SetStaticFieldValue(class, f.name, "I", jvm.IntValue(f.value)); err != nil {
				return err
			}
		}
	}
	return r.restoreHandset(w, h)
}

func (r *Runtime) restoreHandset(w, h int) error {
	for _, f := range []struct {
		name  string
		value int
	}{{"width", w}, {"height", h}, {"height2", h}} {
		if err := r.VM.SetStaticFieldValue(skvm.XDisplayClass, f.name, "I", jvm.IntValue(int32(f.value))); err != nil {
			return err
		}
	}
	x, y := (r.frameWidth-w)/2, (r.frameHeight-h)/2
	crop := func(pixels []byte) []byte {
		if len(pixels) == 0 {
			return nil
		}
		dst := make([]byte, w*h*4)
		for row := 0; row < h; row++ {
			start := ((row+y)*r.frameWidth + x) * 4
			copy(dst[row*w*4:], pixels[start:start+w*4])
		}
		return dst
	}
	r.frameRGBA, r.refreshFrame = crop(r.frameRGBA), crop(r.refreshFrame)
	screen := r.checkpointSurface
	screen.width, screen.height, screen.rgba = w, h, crop(screen.rgba)
	r.frameWidth, r.frameHeight = w, h
	bounds := paintRect{maxX: w, maxY: h}
	if g := r.screenGraphicsContext; g != nil {
		g.width, g.height, g.pixels = w, h, r.frameRGBA
		g.clip, g.deviceClip = bounds, bounds
		g.translateX, g.translateY = 0, 0
	}
	r.pendingPaint = r.pendingPaint.intersect(bounds)
	return r.repaintNewCurrentCanvas(r.currentDisplayable)
}

// ValidateSaves rebuilds open storage objects while guest threads are detached.
func (p *PreparedJavaSession) ValidateSaves(live backend.SaveStore) error {
	return p.heap.rebuildCheckpointSaves(live)
}

// Commit reads the current saves before displacing the old session, flushes
// only its previously issued writes, then rebuilds once more if they changed
// those saves. All failure paths leave the old runtime alive.
func (p *PreparedJavaSession) Commit(ctx context.Context, previous *Runtime, live backend.SaveStore, framebuffer backend.Framebuffer, audio backend.AudioSink) (*Runtime, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p == nil || p.runtime == nil || live == nil {
		return nil, fmt.Errorf("SKT checkpoint requires preparation and a live save store")
	}
	runtime := p.runtime
	w, h, err := backend.ValidateFramebuffer(framebuffer)
	if err != nil {
		return nil, err
	}
	if w != runtime.frameWidth || h != runtime.frameHeight {
		return nil, fmt.Errorf("SKT checkpoint framebuffer dimensions disagree")
	}
	if previous != nil {
		if previous.Archive == nil || previous.Archive.identity != runtime.Archive.identity {
			return nil, backend.ErrCheckpointIdentity
		}
		parked, release, err := previous.parkCheckpoint(ctx)
		if err != nil {
			return nil, err
		}
		defer release()
		instant := previous.pace.Now()
		defer previous.pace.Rebase(instant)
		// The old session is captured only to prove it is at a boundary a
		// checkpoint can be taken at; its writes are stored below.
		if _, _, err = previous.captureJavaState(parked); err != nil {
			return nil, err
		}
	}
	if err = p.ValidateSaves(live); err != nil {
		return nil, err
	}
	if previous != nil {
		wrote, err := previous.flushCheckpointSaves(ctx)
		if err != nil {
			return nil, err
		}
		if wrote {
			if err = p.ValidateSaves(live); err != nil {
				return nil, err
			}
		}
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if previous != nil {
		previous.AttachSaveStore(nil)
		previous.audioTimeline().SetSink(nil)
		previous.transition("checkpoint replacement", StateDestroyed)
		previous.wakeWorkers()
	}
	runtime.pace.Rebase(time.Unix(0, p.saved.Instant))
	_ = runtime.vibrator.RestoreState(p.saved.Vibration)
	runtime.AttachSaveStore(live)
	runtime.checkpointSurface.output = framebuffer
	runtime.audio.ActivateOutputClock()
	runtime.audio.SetSink(audio)
	p.threads.Start()
	p.runtime = nil
	return runtime, nil
}

func (runtime *Runtime) ResumeCheckpointOutput() {
	if runtime != nil {
		runtime.audioTimeline().ResumeOutput()
	}
}
