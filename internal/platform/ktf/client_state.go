package ktf

import (
	"bytes"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/movingwoo/wfeature/internal/armcore"
	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
)

// clientStateVersion is the layout of clientState. Version 1 carried the
// content of the storage tables in its heap record.
const clientStateVersion = 2

// clientState joins the execution, heap, platform and logical device records.
// Immutable archive resources and Host output are owned by the enclosing
// session checkpoint, and saves by the save store: the record names what the
// title has open and holds none of it. A caller must serialize whole service
// rounds, input and clock changes as well as holding client.run during capture.
type clientState struct {
	Version                                 uint32
	ImageHash                               [32]byte
	ImageName                               []byte
	ImageBSS                                uint32
	Core                                    armcore.CoreState
	Thread                                  armcore.RootThreadState
	Metadata                                runtimeMetadataState
	Heap                                    runtimeHeapState
	Workers                                 []guestWorkerState
	WorkerStackCount                        int
	FreeWorkerStacks                        []uint32
	Initialized, Prepared                   bool
	InitParameters                          []uint32
	Argument                                uint32
	Executable                              Executable
	Subscriber                              string
	Authentication                          backend.AuthenticationStatus
	Frame                                   []byte
	FrameWidth, FrameHeight                 int
	ScreenWidth, ScreenHeight               int
	FlushCount                              uint32
	DisplayUpdates                          uint32 `json:",omitzero"` // Read slots that stored widget redraws separately.
	FramePending, PartialFrame, ForcedSlice bool
	Speed                                   float64
	ClientWake, LastPaint, NextRoundPaint   heapDeadline
	PaintLoad                               float64
	PaintCost, EntryCost                    time.Duration
	WorkBaseline                            uint64
	ThreadSliceSteps                        uint64
	ServiceSteps                            uint64
	ServiceWait                             time.Duration
	Audio                                   *backend.AudioState
	Vibration                               backend.VibrationState
}

func (client *Client) captureClientState() (clientState, error) {
	return client.captureClientStateAt(client.Now())
}

func (client *Client) captureClientStateAt(now time.Time) (clientState, error) {
	if client == nil || client.Core() == nil || client.Thread == nil || client.runtime == nil || client.workersStopped || client.activeWorker != nil || client.ServiceDepth != 0 || client.ActiveTimer != nil || !client.ServingDue.IsZero() || client.skipPaint {
		return clientState{}, fmt.Errorf("KTF client capture requires an idle, running session")
	}
	if client.prepared != nil && client.prepared != client.runtime {
		return clientState{}, fmt.Errorf("KTF client initialization is incomplete")
	}
	// Every guest-clock offset, including editor cycles and worker waits, uses
	// this instant. Copying a large heap must not shorten the saved waits.
	saved := clientState{Version: clientStateVersion, ImageHash: client.revision.Hash(), ImageName: []byte(client.image.Name), ImageBSS: client.image.BSSSize,
		WorkerStackCount: client.workerStackCount, FreeWorkerStacks: slices.Clone(client.freeWorkerStacks),
		Initialized: client.initializationStarted, Prepared: client.prepared != nil, InitParameters: slices.Clone(client.initParameters),
		Argument: client.argument, Executable: client.executable, Subscriber: client.SubscriberNumber, Authentication: client.authentication,
		Frame: bytes.Clone(client.FrameRGBA), FrameWidth: client.FrameWidth, FrameHeight: client.FrameHeight,
		// At this idle boundary only the presentation count crosses into the next paint.
		// Keeping a single counter also lets earlier readers open this slot.
		ScreenWidth: client.ScreenWidth, ScreenHeight: client.ScreenHeight, FlushCount: client.FlushCount + client.DisplayUpdates,
		FramePending: client.FramePending, PartialFrame: client.PartialFrame, ForcedSlice: client.forcedSlice,
		Speed: client.SpeedOrDefault(), ClientWake: captureHeapDeadline(client.ClientWakeAt, now), LastPaint: captureHeapDeadline(client.lastPaint, now),
		NextRoundPaint: captureHeapDeadline(client.NextRoundPaint, now), PaintLoad: client.PaintLoad, PaintCost: client.PaintCost, EntryCost: client.EntryCost,
		WorkBaseline: client.WorkBaseline, ThreadSliceSteps: client.ThreadSliceSteps, ServiceSteps: client.ServiceSteps, ServiceWait: client.ServiceWait}
	workers, roots, err := client.captureWorkerStates(now)
	if err != nil {
		return clientState{}, err
	}
	saved.Workers = workers
	saved.Vibration, err = client.Vibrator.CaptureState()
	if err != nil {
		return clientState{}, err
	}
	saved.Thread, err = client.Core().CaptureRootThread(client.Thread)
	if err != nil {
		return clientState{}, err
	}
	saved.Metadata, err = client.runtime.captureMetadataState()
	if err != nil {
		return clientState{}, err
	}
	saved.Heap, err = client.runtime.captureHeapStateAt(roots, now)
	if err != nil {
		return clientState{}, err
	}
	saved.Core, err = client.Core().CaptureState()
	if err != nil {
		return clientState{}, err
	}
	if client.Audio != nil {
		audio, err := client.Audio.CaptureStateAt(now)
		if err != nil {
			return clientState{}, err
		}
		saved.Audio = &audio
	}
	if err := client.validateClientState(saved); err != nil {
		return clientState{}, err
	}
	return saved, nil
}

func (client *Client) validateClientState(saved clientState) error {
	if saved.Version != clientStateVersion || !bytes.Equal(saved.ImageName, []byte(client.image.Name)) || saved.ImageBSS != client.image.BSSSize || saved.ImageHash != client.revision.Hash() {
		return fmt.Errorf("KTF client checkpoint belongs to another image or version")
	}
	if len(saved.Workers) > maxGuestWorkers || saved.WorkerStackCount < 0 || saved.WorkerStackCount > maxGuestWorkers || len(saved.FreeWorkerStacks) > maxGuestWorkers || len(saved.InitParameters) != 0 && len(saved.InitParameters) != 5 || !saved.Prepared && len(saved.InitParameters) != 0 {
		return fmt.Errorf("KTF client tables exceed limits or initialization is inconsistent")
	}
	if saved.Thread.StepBudget != 0 || !stackContains(wipicrt.ThreadStackBase, saved.Thread.Context.Registers[armcore.RegisterSP]) || saved.WorkBaseline > saved.Core.Steps {
		return fmt.Errorf("KTF client root thread or instruction baseline is invalid")
	}
	if saved.ThreadSliceSteps != client.ThreadSliceSteps || saved.ServiceSteps != client.ServiceSteps || saved.ServiceWait != client.ServiceWait {
		return fmt.Errorf("KTF client service policy is incompatible")
	}
	if len(saved.Subscriber) > 64 || !bytes.Equal([]byte(saved.Subscriber), bytes.ToValidUTF8([]byte(saved.Subscriber), nil)) {
		return fmt.Errorf("KTF client subscriber is invalid")
	}
	switch saved.Authentication {
	case "", backend.AuthenticationOff, backend.AuthenticationUnsupported, backend.AuthenticationGuestManaged, backend.AuthenticationKTFCertificate23, backend.AuthenticationKTFCertificate52, backend.AuthenticationKTFSubscriber, backend.AuthenticationKTFSaveSubscriber:
	default:
		return fmt.Errorf("KTF client authentication state is invalid")
	}
	if saved.ScreenWidth < 0 || saved.ScreenHeight < 0 || saved.ScreenWidth > wipicrt.MaxWIPICFramebufferSide || saved.ScreenHeight > wipicrt.MaxWIPICFramebufferSide || (saved.ScreenWidth == 0) != (saved.ScreenHeight == 0) {
		return fmt.Errorf("KTF client screen shape is invalid")
	}
	if len(saved.Frame) == 0 {
		if saved.FrameWidth != 0 || saved.FrameHeight != 0 {
			return fmt.Errorf("KTF client retained screen is missing")
		}
	} else if !validHeapImageSize(saved.FrameWidth, saved.FrameHeight) || uint64(len(saved.Frame)) != uint64(saved.FrameWidth)*uint64(saved.FrameHeight)*4 {
		return fmt.Errorf("KTF client retained screen shape is invalid")
	}
	if math.IsNaN(saved.Speed) || math.IsInf(saved.Speed, 0) || saved.Speed < 0.1 || saved.Speed > 16 || math.IsNaN(saved.PaintLoad) || math.IsInf(saved.PaintLoad, 0) || saved.PaintLoad < 0 || saved.PaintCost < 0 || saved.EntryCost < 0 {
		return fmt.Errorf("KTF client pacing state is invalid")
	}
	for _, deadline := range []heapDeadline{saved.ClientWake, saved.LastPaint, saved.NextRoundPaint} {
		if !deadline.Set && deadline.Remaining != 0 {
			return fmt.Errorf("KTF client deadline is invalid")
		}
	}
	if err := saved.Vibration.Validate(); err != nil {
		return err
	}
	return validateClientAudio(saved)
}

// Reject a corrupted repeat origin before Audio.Advance could spend unbounded
// time replaying cycles. Ordinary pending events remain pending; capture never
// emits, stops or advances a sound to make a record acceptable.
func validateClientAudio(saved clientState) error {
	elapsed := float64(max(time.Duration(0), saved.Heap.Control.ClockAge)) * saved.Speed
	if elapsed >= float64(math.MaxInt64) {
		return fmt.Errorf("KTF guest clock exceeds the audio duration range")
	}
	handles := make(map[backend.AudioHandle]bool)
	if saved.Audio != nil {
		if err := backend.ValidateAudioCatchup(*saved.Audio, time.Duration(elapsed)); err != nil {
			return fmt.Errorf("KTF checkpoint: %w", err)
		}
		for _, sound := range saved.Audio.Sounds {
			handles[sound.Handle] = true
		}
	}
	for _, clip := range saved.Heap.Roots.Clips {
		if clip.Loaded && !handles[clip.Handle] {
			return fmt.Errorf("KTF Java clip has no loaded audio handle")
		}
	}
	for _, clip := range saved.Heap.Control.Clips {
		if clip.Loaded && !handles[clip.Handle] {
			return fmt.Errorf("KTF C clip has no loaded audio handle")
		}
	}
	return validateMediaHeap(saved.Heap, saved.Audio)
}

// restoreClientState is for a fresh, detached LoadClient with registered native
// implementations. The caller discards it on any error. No guest startup,
// callback, output or save write runs, and no worker starts before validation.
//
// It is the whole restore in one call: the storage the record names is filled
// at once from whatever store the client has attached, and from nothing when
// it has none. A session load uses restoreClientStateForActivation and fills
// it when the load commits.
func (client *Client) restoreClientState(saved clientState, limits armcore.CoreOptions, sink backend.AudioSink) error {
	if err := client.restoreClientStateForActivation(saved, limits, sink, nil); err != nil {
		return err
	}
	if err := client.bindRestoredStorage(saveAdapterState{Version: saveAdapterVersion}, client.SaveStore); err != nil {
		client.StopThreads()
		return err
	}
	client.runtime.restoredStorage = nil
	return nil
}

func (client *Client) restoreClientStateForActivation(saved clientState, limits armcore.CoreOptions, sink backend.AudioSink, activation *clientActivation) error {
	if client == nil || client.runtime == nil || client.Core().Steps() != 0 || client.prepared != nil || len(client.workers) != 0 || client.initializationStarted {
		return fmt.Errorf("KTF client restoration requires a fresh detached runtime")
	}
	if err := client.validateClientState(saved); err != nil {
		return err
	}
	core, err := armcore.NewCoreFromState(saved.Core, limits)
	if err != nil {
		return err
	}
	thread, err := core.RestoreRootThread(saved.Thread, 0)
	if err != nil {
		return err
	}
	client.AttachCore(core, thread)
	if err := client.validateWorkerStacks(saved.Workers, saved.WorkerStackCount, saved.FreeWorkerStacks); err != nil {
		return err
	}
	if saved.Executable != (Executable{}) {
		executable, err := client.readExecutable(saved.Executable.Address)
		if err != nil {
			return err
		}
		if executable != saved.Executable {
			return fmt.Errorf("KTF executable descriptor differs from restored memory")
		}
	}
	if err := client.runtime.restoreMetadataState(saved.Metadata); err != nil {
		return err
	}
	var audio *backend.Audio
	if saved.Audio != nil {
		audio, err = backend.NewAudioFromStateWithClock(*saved.Audio, sink, client.Now)
		if err != nil {
			return err
		}
		audio.SetLogger(client.Logger)
	}
	now := client.Now()
	heapContext := &heapNativeContext{runtime: client.runtime, now: now, audioState: saved.Audio}
	roots, err := client.runtime.restoreHeapWithContext(saved.Heap, heapContext)
	if err != nil {
		return err
	}
	workers, timers, err := client.decodeWorkerStates(saved.Workers, roots, now, saved.Heap.JVM.NextExecution)
	if err != nil {
		return err
	}
	if err := client.Vibrator.RestoreState(saved.Vibration); err != nil {
		return err
	}
	client.initializationStarted = saved.Initialized
	if saved.Prepared {
		client.setRuntimes(client.runtime, client.runtime)
	}
	client.initParameters = slices.Clone(saved.InitParameters)
	client.argument, client.executable = saved.Argument, saved.Executable
	client.SubscriberNumber, client.authentication = saved.Subscriber, saved.Authentication
	client.FrameRGBA, client.FrameWidth, client.FrameHeight = bytes.Clone(saved.Frame), saved.FrameWidth, saved.FrameHeight
	client.ScreenWidth, client.ScreenHeight, client.FlushCount = saved.ScreenWidth, saved.ScreenHeight, saved.FlushCount
	client.DisplayUpdates = saved.DisplayUpdates
	if err := heapContext.restoreCardViewport(); err != nil {
		return err
	}
	client.FramePending, client.PartialFrame, client.forcedSlice = saved.FramePending, saved.PartialFrame, saved.ForcedSlice
	client.SpeedMultiplier, client.ClientWakeAt = saved.Speed, saved.ClientWake.restore(now)
	client.lastPaint, client.NextRoundPaint = saved.LastPaint.restore(now), saved.NextRoundPaint.restore(now)
	client.PaintLoad, client.PaintCost, client.EntryCost, client.WorkBaseline = saved.PaintLoad, saved.PaintCost, saved.EntryCost, saved.WorkBaseline
	client.Audio = audio
	if audio != nil {
		elapsed := time.Duration(float64(max(saved.Heap.Control.ClockAge, 0)) * saved.Speed)
		if err := audio.RebasePlaybackClock(elapsed, saved.Speed); err != nil {
			return err
		}
	}
	client.workerStackCount, client.freeWorkerStacks = saved.WorkerStackCount, slices.Clone(saved.FreeWorkerStacks)
	client.workers, client.runningTimerTasks = workers, timers
	// Frame sampling and diagnostic caches start empty. The retained LCD above
	// remains exact even when the back buffer contains unflushed drawing.
	client.FrameSampleAt, client.LastSample = time.Time{}, nil
	if activation != nil {
		*activation = clientActivation{client: client, constructed: now, editors: heapContext.restoredEditors, vibration: saved.Vibration}
	}
	for _, worker := range workers {
		go worker.run(client)
	}
	return nil
}
