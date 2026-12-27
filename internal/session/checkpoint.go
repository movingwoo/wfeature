package session

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/jvm"
	"github.com/movingwoo/wfeature/internal/keypad"
	"github.com/movingwoo/wfeature/internal/platform/detect"
	"github.com/movingwoo/wfeature/internal/platform/ktf"
	"github.com/movingwoo/wfeature/internal/platform/lgt"
	"github.com/movingwoo/wfeature/internal/platform/skt"
	"github.com/movingwoo/wfeature/internal/platform/skt/clet"
)

var ErrCheckpointUnsupported = errors.New("session: execution checkpoints are unsupported for this platform or variant")

type checkpointPointerState struct {
	Down bool
	X, Y int32
}

type checkpointSessionState struct {
	Version     uint32
	Speed       float64
	Paused      bool
	LastTickSet bool
	LastTickAge time.Duration
	Pad         keypad.PadState
	Repeat      keypad.RepeatState
	HeldKeys    []int32
	Pointer     checkpointPointerState
}

// ktfOptions passes the screen through as the Host gave it, zero included: a
// KTF start that names no screen is started on the one its descriptor
// declares, so the default is the platform's to answer rather than this
// package's 240x320. See ktf.PackagedScreen.
func ktfOptions(options Options) ktf.SessionOptions {
	return ktf.SessionOptions{DisableAuthentication: options.DisableAuthentication, SaveStore: options.SaveStore,
		AudioSink: options.AudioSink, FrameSink: backend.FrameSink{Output: options.FrameUpdates, Scale: options.Scale, Epoch: options.FrameEpoch},
		Speed: options.Speed, TraceLimit: options.TraceLimit, Logger: options.Logger, Width: options.Width, Height: options.Height, Clock: options.Clock}
}

func cletOptions(options Options) clet.SessionOptions {
	return clet.SessionOptions{DisableAuthentication: options.DisableAuthentication, SaveStore: options.SaveStore,
		AudioSink: options.AudioSink, FrameSink: backend.FrameSink{Output: options.FrameUpdates, Scale: options.Scale, Epoch: options.FrameEpoch},
		Speed: options.Speed, TraceLimit: options.TraceLimit, Logger: options.Logger, Width: options.Width, Height: options.Height, Clock: options.Clock}
}

func ktfNativeOptions(options Options) ktf.NativeSessionOptions {
	return ktf.NativeSessionOptions{DisableAuthentication: options.DisableAuthentication, SaveStore: options.SaveStore, AudioSink: options.AudioSink,
		Speed: options.Speed, Logger: options.Logger, Width: options.Width, Height: options.Height, Clock: options.Clock}
}

func lgtOptions(options Options) lgt.SessionOptions {
	return lgt.SessionOptions{DisableAuthentication: options.DisableAuthentication, Logger: options.Logger,
		AudioSink: options.AudioSink, SaveStore: options.SaveStore,
		Width: options.width(), Height: options.height(), Speed: options.Speed}
}

// CanCheckpoint reports whether the current execution variant has a codec.
// Capture can still refuse a busy or unsupported continuation or save store.
func (s *Session) CanCheckpoint() bool {
	return s != nil && s.engine != nil && s.engine.canCheckpoint()
}

// ArchiveIdentity names the immutable archive a checkpoint must reopen.
func (s *Session) ArchiveIdentity() [32]byte { return s.archiveIdentity }

// Speed reports the current guest pace, including a restored checkpoint's pace.
func (s *Session) Speed() float64 { return backend.ClampSpeed(s.speed) }

// ResumeCheckpointOutput reconstructs logical audio after the Host invalidates
// its previous frame/audio queues. It does not run guest code.
func (s *Session) ResumeCheckpointOutput() {
	if s != nil && s.engine != nil {
		s.engine.resumeCheckpointOutput()
	}
}

func (s *Session) checkpointNow() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *Session) captureCheckpointSession() (checkpointSessionState, error) {
	saved := checkpointSessionState{Version: 1, Speed: s.speed, Paused: s.paused, LastTickSet: !s.lastTick.IsZero(), HeldKeys: slices.Clone(s.heldKeys), Pointer: s.pointerHeld}
	if saved.LastTickSet {
		now := s.checkpointNow()
		saved.LastTickAge = now.Sub(s.lastTick)
		if saved.LastTickAge == math.MinInt64 || !now.Add(-saved.LastTickAge).Equal(s.lastTick) {
			return checkpointSessionState{}, fmt.Errorf("session checkpoint repeat clock exceeds its duration range")
		}
	}
	var err error
	saved.Pad, err = s.held.CaptureState()
	if err != nil {
		return checkpointSessionState{}, err
	}
	saved.Repeat, err = s.repeat.CaptureState()
	if err != nil {
		return checkpointSessionState{}, err
	}
	_, _, err = saved.validate()
	return saved, err
}

func (saved checkpointSessionState) validate() (keypad.Pad, keypad.Repeat, error) {
	invalid := func() (keypad.Pad, keypad.Repeat, error) {
		return keypad.Pad{}, keypad.Repeat{}, fmt.Errorf("session checkpoint has invalid settings, input or clock")
	}
	if saved.Version != 1 || math.IsNaN(saved.Speed) || math.IsInf(saved.Speed, 0) || saved.Speed < 0 || saved.Speed > 16 || saved.Speed > 0 && saved.Speed < 0.1 ||
		saved.LastTickAge == math.MinInt64 || !saved.LastTickSet && saved.LastTickAge != 0 ||
		math.Abs(float64(saved.LastTickAge))*backend.ClampSpeed(saved.Speed) >= float64(math.MaxInt64) ||
		len(saved.HeldKeys) > 64 || !saved.Pointer.Down && (saved.Pointer.X != 0 || saved.Pointer.Y != 0) {
		return invalid()
	}
	pad, err := keypad.RestorePad(saved.Pad, nil)
	if err != nil {
		return keypad.Pad{}, keypad.Repeat{}, err
	}
	repeat, err := keypad.RestoreRepeat(saved.Repeat)
	if err != nil {
		return keypad.Pad{}, keypad.Repeat{}, err
	}
	seen := make(map[int32]bool, len(saved.HeldKeys))
	code, down := pad.Held()
	found := !down
	for _, key := range saved.HeldKeys {
		if seen[key] {
			return invalid()
		}
		seen[key] = true
		found = found || ktfKeyCode(key) == code
	}
	if !found {
		return invalid()
	}
	return pad, repeat, nil
}

// CaptureCheckpoint runs on the same owning goroutine as Tick and SendKey.
// Hosts enqueue it between whole rounds and exclude external save operations
// for the duration. It does not invoke lifecycle callbacks. A canceled request
// produces no checkpoint, and a refusal leaves the current session usable.
//
// A checkpoint is execution state only. It holds no ordinary save, and taking
// one never reverts or removes a save. A session without a save store cannot
// be captured: a load has nowhere to find the saves of such a session.
//
// The one thing a capture writes is what the game had already written: a
// write the game issued and the host still holds (an open file's buffer, a
// key the store refused earlier) is given to the store first, because the
// checkpoint will not carry it and a load displaces the session that has it.
// Nothing the game has not issued is written. When the store refuses, the
// capture is refused with backend.ErrCheckpointSaveWrite and the game keeps
// running with its writes still pending.
func (s *Session) CaptureCheckpoint(ctx context.Context) ([]byte, error) {
	return s.captureCheckpoint(ctx, nil)
}

// CaptureCheckpointWithFrame also copies the last presented picture while
// guest workers are parked. The frame is empty before the first presentation.
func (s *Session) CaptureCheckpointWithFrame(ctx context.Context) ([]byte, backend.Frame, error) {
	var frame backend.Frame
	data, err := s.captureCheckpoint(ctx, &frame)
	if err != nil {
		return nil, backend.Frame{}, err
	}
	return data, frame, nil
}

func (s *Session) captureCheckpoint(ctx context.Context, frame *backend.Frame) (data []byte, err error) {
	if s == nil || !s.Running() {
		return nil, ErrNotRunning
	}
	if s.inFlight {
		return nil, ErrCallInProgress
	}
	if !s.CanCheckpoint() {
		return nil, ErrCheckpointUnsupported
	}
	err = s.guarded("session checkpoint capture", func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		guestSpeed := s.engine.speed()
		if backend.ClampSpeed(s.speed) != guestSpeed {
			return fmt.Errorf("session checkpoint guest and repeat speeds disagree")
		}
		captureShared := func() ([]byte, error) {
			shared, err := s.captureCheckpointSession()
			if err != nil {
				return nil, err
			}
			if frame != nil {
				*frame = s.engine.checkpointFrame()
			}
			return backend.EncodeCheckpointRecord(shared)
		}
		checkpoint, err := s.engine.captureCheckpoint(ctx, captureShared)
		if err != nil {
			return err
		}
		data, err = backend.EncodeCheckpoint(checkpoint)
		if err != nil {
			return err
		}
		return ctx.Err()
	})
	if err != nil {
		data = nil
	}
	return data, err
}

// ValidateCheckpoint prepares a dormant runtime and checks that its open saves
// can be read from the destination store. The prepared runtime is discarded
// without running guest callbacks, publishing output or writing saves.
func ValidateCheckpoint(ctx context.Context, archive, data []byte, options Options) error {
	return (PreparedArchive{data: archive}).ValidateCheckpoint(ctx, data, options)
}

// ValidateCheckpoint checks the destination saves and the prepared game's identity.
func (a PreparedArchive) ValidateCheckpoint(ctx context.Context, data []byte, options Options) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = backend.GuestPanic(options.Logger, "session checkpoint validation", recovered)
		}
	}()
	_, err = a.restoreCheckpoint(ctx, data, options, nil, true)
	return err
}

// RestoreCheckpoint constructs a session after process restart without replaying
// guest startup. The caller must own the destination save directory. Output and
// input reconciliation belong to the Host after this function succeeds.
//
// The restored game runs over options.SaveStore as it is: the saves on disk
// are neither replaced nor reverted, and the game reads and writes them there.
// Whatever the checkpoint says the game had open is filled from that store,
// with reads only; a save that cannot be read refuses the restoration with
// backend.ErrCheckpointSaveRead.
func RestoreCheckpoint(ctx context.Context, archive, data []byte, options Options) (*Session, error) {
	return (PreparedArchive{data: archive}).RestoreCheckpoint(ctx, data, options)
}

// RestoreCheckpoint restores this archive after the Host claims its save directory.
func (a PreparedArchive) RestoreCheckpoint(ctx context.Context, data []byte, options Options) (restored *Session, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			restored, err = nil, backend.GuestPanic(options.Logger, "session checkpoint restoration", recovered)
		}
	}()
	return a.restoreCheckpoint(ctx, data, options, nil, false)
}

// LoadCheckpoint atomically adopts a prepared replacement on this session's
// owning goroutine. The original archive bytes are required even for a running
// session, so replacing a file in the library cannot bypass identity checks.
//
// A load restores execution state only. The game's own saves come first: no
// save is replaced, reverted or removed, the restored game reads the saves as
// they are now, and whatever it writes afterwards lands on top of them.
//
// In order: the checkpoint is validated against a placeholder store that
// answers nothing; the saves it needs are read from the live store; the
// writes the running game had issued and the host still held are stored, as
// CaptureCheckpoint stores them; what the restored game has open is filled
// from the store as it is then; and the running session is replaced. The load
// writes no save of its own, so with nothing pending it makes no store write.
//
// A failed load keeps the running session and reverts nothing. It answers
// backend.ErrCheckpointSaveWrite when the store refused the running game's
// writes, which then stay pending in that game, and
// backend.ErrCheckpointSaveRead when a save could not be read.
func (s *Session) LoadCheckpoint(ctx context.Context, archive, data []byte) error {
	if s == nil || !s.Running() {
		return ErrNotRunning
	}
	if s.inFlight {
		return ErrCallInProgress
	}
	if !s.CanCheckpoint() {
		return ErrCheckpointUnsupported
	}
	return s.guarded("session checkpoint load", func() error {
		if backend.SaveIdentity(archive) != s.archiveIdentity {
			return backend.ErrCheckpointIdentity
		}
		current := PreparedArchive{data: archive, summary: s.summary}
		restored, err := current.restoreCheckpoint(ctx, data, s.options, s, false)
		if err != nil {
			return err
		}
		*s = *restored
		return nil
	})
}

func (a PreparedArchive) restoreCheckpoint(ctx context.Context, data []byte, options Options, previous *Session, validateOnly bool) (*Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	identity := backend.SaveIdentity(a.data)
	checkpoint, err := backend.DecodeCheckpoint(data, identity)
	if err != nil {
		return nil, err
	}
	var platform detect.Platform
	switch checkpoint.Variant {
	case backend.CheckpointKTFJava, backend.CheckpointKTFModule, backend.CheckpointKTFNative:
		platform = detect.KTF
	case backend.CheckpointLGTClet, backend.CheckpointLGTJava, backend.CheckpointLGTEZJava:
		platform = detect.LGT
	case backend.CheckpointSKTScript, backend.CheckpointSKTJava, backend.CheckpointSKTClet:
		platform = detect.SKT
	default:
		return nil, ErrCheckpointUnsupported
	}
	var saved checkpointSessionState
	if err := backend.DecodeCheckpointRecord(checkpoint.Session, &saved); err != nil {
		return nil, err
	}
	pad, repeat, err := saved.validate()
	if err != nil {
		return nil, err
	}
	summary := a.summary
	if summary.Platform == "" {
		summary, err = Inspect(a.data)
		if err != nil {
			return nil, err
		}
	}
	if summary.Platform != string(platform) {
		return nil, ErrCheckpointUnsupported
	}
	restored := &Session{platform: platform, summary: summary, options: options, archiveIdentity: identity,
		speed: saved.Speed, paused: saved.Paused, held: pad, repeat: repeat, heldKeys: slices.Clone(saved.HeldKeys), pointerHeld: saved.Pointer}
	if options.Clock != nil {
		restored.now = options.Clock.Now
	}
	if previous != nil {
		restored.now = previous.now
	}
	// Every shared record is validated before the running session can be
	// displaced. Each platform prepares against a placeholder store. A probe
	// checks the live saves and discards the engine. Commit adopts it.
	if restored.engine, err = restoreEngine(ctx, a.data, checkpoint, platform, saved, options, previous, validateOnly); err != nil || validateOnly {
		return nil, err
	}
	restored.options.Speed = saved.Speed
	now := restored.checkpointNow()
	restored.startedAt = now
	if saved.LastTickSet {
		restored.lastTick = now.Add(-saved.LastTickAge)
	}
	return restored, nil
}

// restoreEngine prepares the platform session a checkpoint records and
// commits it in place of the one previous was running, which has to be the
// same kind. Each kind first refuses the holds it cannot have: a pointer on a
// platform with no touch handler and a repeat or pad on the ones whose keys
// are a press and a release.
// Validation stops after checking the prepared engine's open saves.
func restoreEngine(ctx context.Context, archive []byte, checkpoint backend.Checkpoint, platform detect.Platform, saved checkpointSessionState, options Options, previous *Session, validateOnly bool) (engine, error) {
	switch {
	case checkpoint.Variant == backend.CheckpointSKTScript:
		if saved.Pointer.Down || saved.Pad.Down || saved.Repeat.Held {
			return nil, fmt.Errorf("SGS checkpoint has unsupported pointer or repeat ownership")
		}
		prepared, err := skt.PrepareScriptCheckpoint(archive, checkpoint, skt.ScriptOptions{AudioSink: options.AudioSink, Logger: options.Logger, DisableAuthentication: options.DisableAuthentication})
		if err != nil {
			return nil, err
		}
		defer prepared.Discard()
		if prepared.Speed() != backend.ClampSpeed(saved.Speed) || prepared.Paused() != saved.Paused {
			return nil, fmt.Errorf("SGS checkpoint settings disagree with session")
		}
		surface, err := restoredSurface(prepared.Frame())
		if err != nil {
			return nil, err
		}
		old, err := displaced[sktScriptEngine](previous)
		if err != nil {
			return nil, err
		}
		warnPreparationStoreCalls(options, prepared)
		if validateOnly {
			return nil, validateCheckpointSaves(ctx, options.SaveStore, prepared)
		}
		script, err := prepared.Commit(ctx, old.script, options.SaveStore, surface)
		if err != nil {
			return nil, err
		}
		return sktScriptEngine{script, surface}, nil
	case checkpoint.Variant == backend.CheckpointSKTJava || checkpoint.Variant == backend.CheckpointLGTEZJava:
		if saved.Pointer.Down || saved.Pad.Down {
			return nil, fmt.Errorf("SKT checkpoint has unsupported shared pointer or pad ownership")
		}
		prepared, err := skt.PrepareJavaCheckpoint(archive, checkpoint, skt.Options{DisableAuthentication: options.DisableAuthentication, JVM: jvm.Options{Logger: options.Logger}})
		if err != nil {
			return nil, err
		}
		defer prepared.Discard()
		if prepared.Speed() != backend.ClampSpeed(saved.Speed) {
			return nil, fmt.Errorf("SKT checkpoint guest and repeat speeds disagree")
		}
		if options.Width == 0 && options.Height == 0 {
			if err := prepared.ApplyAutomaticScreen(); err != nil {
				return nil, err
			}
		}
		surface, err := restoredSurface(prepared.Frame())
		if err != nil {
			return nil, err
		}
		old, err := displaced[sktJavaEngine](previous)
		if err != nil {
			return nil, err
		}
		warnPreparationStoreCalls(options, prepared)
		if validateOnly {
			return nil, validateCheckpointSaves(ctx, options.SaveStore, prepared)
		}
		if saved.Paused {
			prepared.SuspendWorkers()
		}
		runtime, err := prepared.Commit(ctx, old.runtime, options.SaveStore, surface, options.AudioSink)
		if err != nil {
			return nil, err
		}
		return sktJavaEngine{runtime, surface}, nil
	case checkpoint.Variant == backend.CheckpointSKTClet:
		program, _, err := sktNativeProgram(archive, options.DisableAuthentication)
		if err != nil {
			return nil, err
		}
		if saved.Repeat.Held || saved.Pointer.Down && !program.PointerEvents {
			return nil, fmt.Errorf("SKT Clet checkpoint has unsupported pointer or repeat ownership")
		}
		prepared, err := clet.PrepareCheckpoint(program, checkpoint, cletOptions(options))
		if err != nil {
			return nil, err
		}
		defer prepared.Discard()
		if err := sameSpeed(prepared, saved); err != nil {
			return nil, err
		}
		old, err := displaced[cletEngine](previous)
		if err != nil {
			return nil, err
		}
		warnPreparationStoreCalls(options, prepared)
		if validateOnly {
			return nil, validateCheckpointSaves(ctx, options.SaveStore, prepared)
		}
		committed, err := prepared.Commit(ctx, old.session, options.SaveStore)
		if err != nil {
			return nil, err
		}
		committed.TimeHostPhases(options.TraceLimit > 0)
		return cletEngine{committed}, nil
	case platform == detect.LGT:
		// This platform has no repeat event and no pointer, and its pad is the
		// platform's own: none of the three can be held at this layer.
		if saved.Pointer.Down || saved.Pad.Down || saved.Repeat.Held {
			return nil, fmt.Errorf("LGT checkpoint has unsupported pointer or repeat ownership")
		}
		prepared, err := lgt.PrepareSessionCheckpoint(archive, checkpoint, lgtOptions(options))
		if err != nil {
			return nil, err
		}
		defer prepared.Discard()
		if err := sameSpeed(prepared, saved); err != nil {
			return nil, err
		}
		old, err := displaced[lgtEngine](previous)
		if err != nil {
			return nil, err
		}
		warnPreparationStoreCalls(options, prepared)
		if validateOnly {
			return nil, validateCheckpointSaves(ctx, options.SaveStore, prepared)
		}
		committed, err := prepared.Commit(ctx, old.session, options.SaveStore)
		if err != nil {
			return nil, err
		}
		return lgtEngine{committed}, nil
	case checkpoint.Variant == backend.CheckpointKTFNative:
		if saved.Pointer.Down || saved.Pad.Down || saved.Repeat.Held {
			return nil, fmt.Errorf("native checkpoint has unsupported pointer or repeat ownership")
		}
		prepared, err := ktf.PrepareNativeSessionCheckpoint(archive, checkpoint, ktfNativeOptions(options))
		if err != nil {
			return nil, err
		}
		defer prepared.Discard()
		if err := sameSpeed(prepared, saved); err != nil {
			return nil, err
		}
		old, err := displaced[ktfNativeEngine](previous)
		if err != nil {
			return nil, err
		}
		warnPreparationStoreCalls(options, prepared)
		if validateOnly {
			return nil, validateCheckpointSaves(ctx, options.SaveStore, prepared)
		}
		committed, err := prepared.Commit(ctx, old.session, options.SaveStore)
		if err != nil {
			return nil, err
		}
		return ktfNativeEngine{committed}, nil
	default:
		prepared, err := ktf.PrepareSessionCheckpoint(archive, checkpoint, ktfOptions(options))
		if err != nil {
			return nil, err
		}
		defer prepared.Discard()
		if err := sameSpeed(prepared, saved); err != nil {
			return nil, err
		}
		old, err := displaced[ktfEngine](previous)
		if err != nil {
			return nil, err
		}
		warnPreparationStoreCalls(options, prepared)
		if validateOnly {
			return nil, validateCheckpointSaves(ctx, options.SaveStore, prepared)
		}
		committed, err := prepared.Commit(ctx, old.session, options.SaveStore)
		if err != nil {
			return nil, err
		}
		committed.TimeHostPhases(options.TraceLimit > 0)
		return ktfEngine{committed}, nil
	}
}

func validateCheckpointSaves(ctx context.Context, store backend.SaveStore, prepared interface{ ValidateSaves(backend.SaveStore) error }) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if store == nil {
		return fmt.Errorf("checkpoint validation requires a save store")
	}
	if err := prepared.ValidateSaves(store); err != nil {
		return err
	}
	return ctx.Err()
}

// sameSpeed refuses a checkpoint whose platform record and session record were
// taken at two different paces.
func sameSpeed(prepared interface{ Speed() float64 }, saved checkpointSessionState) error {
	if prepared.Speed() != backend.ClampSpeed(saved.Speed) {
		return fmt.Errorf("session checkpoint guest and repeat speeds disagree")
	}
	return nil
}

// restoredSurface is the capture surface a MIDP checkpoint's last picture is
// put back into, with the flush count it had.
func restoredSurface(frame backend.Frame, flushes uint64) (*captureFramebuffer, error) {
	surface, err := newCaptureFramebuffer(frame.Width, frame.Height)
	if err != nil {
		return nil, err
	}
	copy(surface.rgba, frame.RGBA)
	surface.flushes = flushes
	return surface, nil
}

// warnPreparationStoreCalls says in the log when validating a checkpoint
// reached for a save. Validation runs against a placeholder that answers
// nothing, so such a call changed nothing; it is reported because a restored
// table that was filled from it would not be the saves on disk.
func warnPreparationStoreCalls(options Options, prepared interface{ PreparationStoreCalls() (int, string) }) {
	if calls, first := prepared.PreparationStoreCalls(); calls != 0 && options.Logger != nil {
		options.Logger.Warn("checkpoint validation asked the save store", "calls", calls, "first", first)
	}
}

func (s *Session) checkKeyHold(action string, code int32) error {
	if action == KeyPress && len(s.heldKeys) >= 64 && !slices.Contains(s.heldKeys, code) {
		return fmt.Errorf("session: held key count exceeds 64")
	}
	return nil
}

func (s *Session) noteKeyHold(action string, code int32) {
	index := slices.Index(s.heldKeys, code)
	if action == KeyPress && index < 0 {
		s.heldKeys = append(s.heldKeys, code)
	} else if action == KeyRelease && index >= 0 {
		s.heldKeys = slices.Delete(s.heldKeys, index, index+1)
	}
}

// HeldKeys returns owned Host key codes in press order. It includes holds
// restored from a checkpoint, which a new page connection did not initiate.
func (s *Session) HeldKeys() []int32 { return slices.Clone(s.heldKeys) }

// ReleaseHeldInput delivers releases for the restored timeline's Host holds.
// It runs guest callbacks and may report ErrExited. Hosts call it after resetting
// their output/input epochs; capture and detached validation never call it.
func (s *Session) ReleaseHeldInput(ctx context.Context) error {
	for _, code := range s.HeldKeys() {
		if err := s.SendKey(ctx, KeyRelease, code); err != nil {
			return err
		}
	}
	if point := s.pointerHeld; point.Down {
		return s.SendPointer(ctx, PointerRelease, point.X, point.Y)
	}
	return nil
}
