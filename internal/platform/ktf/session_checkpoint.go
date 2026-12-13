package ktf

import (
	"context"
	"errors"
	"fmt"
	"image"
	"runtime"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/jvm"
	"github.com/movingwoo/wfeature/internal/platform/compatibility"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
)

var ErrCheckpointBusy = errors.New("KTF checkpoint requires an idle session boundary")

// sessionCheckpointVersion is the layout of sessionCheckpointState and of the
// records inside it. Version 1 carried the content of every storage table.
// Version 2 is version 3 without GraphicsContext, and version 3 is version 4
// without WholeFrameFlush and TitleRepaint. Version 5 added UIC widgets.
// Version 6 also records callback addresses, field bounds and Java key origin.
const sessionCheckpointVersion = 4
const sessionCheckpointUICVersion = 6

type sessionCheckpointState struct {
	Version               uint32
	TimerLimit            int
	DisableAuthentication bool
	Client                clientState
	Adapters              saveAdapterState
	// GraphicsContext is the layout of the WIPI C graphics contexts in the
	// record's memory: graphicsContextHandset for a session that follows the
	// handset's record, zero for one restored from a version 2 record, whose
	// contexts were written in the earlier 52-byte one. See
	// wipicrt.Runtime.LegacyGraphicsContext.
	GraphicsContext uint32
	// WholeFrameFlush and TitleRepaint are the client's: whether the flush the
	// Host still holds covered the whole screen out of the screen framebuffer,
	// and whether the title has asked for a repaint since. A record taken
	// between such a flush and that repaint would otherwise keep the flush
	// against it; see wipicrt.Runtime.BeginCardPaint.
	WholeFrameFlush, TitleRepaint bool
}

type sessionCheckpointWithUIC struct {
	Version               uint32
	Session               sessionCheckpointState
	UICText               wipicrt.UICTextSnapshot
	VisibleUICText        uint32
	VisibleUICBounds      image.Rectangle
	UICWidgetModes        bool
	DiscardJavaUICCarrier bool
}

// Version 5 retained only a bit for each registered callback.
type sessionCheckpointWithUICV5 struct {
	Version uint32
	Session sessionCheckpointState
	UICText struct {
		LastHandle uint32
		Fields     []uicTextRecordV5
	}
	VisibleUICText uint32
	UICWidgetModes bool
}

type uicTextRecordV5 struct {
	Handle uint32
	Field  struct {
		Text         []byte
		MaxBytes     uint32
		Enabled      bool
		Revision     uint64
		CallbackMask uint32
		Cycle        wipicrt.UICKeyCycle
	}
}

// sessionCheckpointStateV3 is a version 3 record, which predates the two
// presentation flags.
type sessionCheckpointStateV3 struct {
	Version               uint32
	TimerLimit            int
	DisableAuthentication bool
	Client                clientState
	Adapters              saveAdapterState
	GraphicsContext       uint32
}

// sessionCheckpointStateV2 is a version 2 record, which predates the field.
type sessionCheckpointStateV2 struct {
	Version               uint32
	TimerLimit            int
	DisableAuthentication bool
	Client                clientState
	Adapters              saveAdapterState
}

// graphicsContextHandset marks a record whose contexts follow the handset's
// layout.
const graphicsContextHandset = 1

// Earlier sessions have no UIC widgets. Versions 2 and 3 also hold no
// whole-screen flush. Version 2 keeps the earlier graphics context layout.
func decodeSessionCheckpoint(data []byte) (sessionCheckpointWithUIC, error) {
	var record sessionCheckpointWithUIC
	version, err := backend.CheckpointRecordVersion(data)
	if err != nil {
		return record, err
	}
	record.Version = version
	switch version {
	case 2:
		var earlier sessionCheckpointStateV2
		if err := backend.DecodeCheckpointRecord(data, &earlier); err != nil {
			return record, err
		}
		record.Session = sessionCheckpointState{Version: sessionCheckpointVersion, TimerLimit: earlier.TimerLimit,
			DisableAuthentication: earlier.DisableAuthentication, Client: earlier.Client, Adapters: earlier.Adapters}
	case 3:
		var earlier sessionCheckpointStateV3
		if err := backend.DecodeCheckpointRecord(data, &earlier); err != nil {
			return record, err
		}
		record.Session = sessionCheckpointState{Version: sessionCheckpointVersion, TimerLimit: earlier.TimerLimit,
			DisableAuthentication: earlier.DisableAuthentication, Client: earlier.Client, Adapters: earlier.Adapters,
			GraphicsContext: earlier.GraphicsContext}
	case sessionCheckpointVersion:
		if err := backend.DecodeCheckpointRecord(data, &record.Session); err != nil {
			return record, err
		}
	case 5:
		var earlier sessionCheckpointWithUICV5
		if err := backend.DecodeCheckpointRecord(data, &earlier); err != nil {
			return record, err
		}
		if len(earlier.UICText.Fields) > wipicrt.MaxUICFields {
			return record, fmt.Errorf("%w: too many UIC components", backend.ErrCheckpointDamaged)
		}
		record.Session, record.VisibleUICText, record.UICWidgetModes = earlier.Session, earlier.VisibleUICText, earlier.UICWidgetModes
		record.UICText.LastHandle = earlier.UICText.LastHandle
		for _, entry := range earlier.UICText.Fields {
			field := entry.Field
			record.UICText.Fields = append(record.UICText.Fields, wipicrt.UICTextRecord{Handle: entry.Handle, Field: wipicrt.UICTextField{
				Text: field.Text, MaxBytes: field.MaxBytes, Enabled: field.Enabled, Revision: field.Revision,
				CallbackMask: field.CallbackMask, Cycle: field.Cycle,
			}})
		}
	case sessionCheckpointUICVersion:
		if err := backend.DecodeCheckpointRecord(data, &record); err != nil {
			return record, err
		}
	default:
		return record, fmt.Errorf("KTF checkpoint session record is version %d and this build reads through %d: %w", version, sessionCheckpointUICVersion, backend.ErrCheckpointVersion)
	}
	if version >= 5 && (record.Session.Version != sessionCheckpointVersion ||
		record.UICText.LastHandle == 0 && (!record.DiscardJavaUICCarrier || record.UICWidgetModes)) {
		return record, fmt.Errorf("%w: KTF checkpoint has an invalid UIC session record", backend.ErrCheckpointDamaged)
	}
	if record.Session.GraphicsContext > graphicsContextHandset {
		return record, fmt.Errorf("%w: KTF checkpoint graphics context layout is unknown", backend.ErrCheckpointDamaged)
	}
	return record, nil
}

func checkpointTimerLimit(options SessionOptions) int {
	if options.TimerLimit <= 0 {
		return wipicrt.SessionDefaultTimerLimit
	}
	return options.TimerLimit
}

func checkpointVariant(client *Client) uint16 {
	if client.IsModule() {
		return backend.CheckpointKTFModule
	}
	return backend.CheckpointKTFJava
}

// CaptureCheckpoint must run between whole session rounds on the Host's session
// goroutine, serialized with keys, cheats, clocks, lifecycle and save imports.
// It never invokes pauseApp. The additional client lock refuses immediately if
// a low-level caller still owns execution; capture does not queue a later save.
// The enclosing shared session supplies Checkpoint.Session before encoding.
//
// It makes no save store call. Every write this runtime takes is stored before
// the call that made it returns, so nothing is waiting for the store when a
// checkpoint is taken, and the record names what the title has open without
// holding any of it. See storage_rebind.go.
func (session *Session) CaptureCheckpoint(ctx context.Context) (backend.Checkpoint, error) {
	return session.CaptureCheckpointWithSession(ctx, nil)
}

// CaptureCheckpointWithSession obtains the shared session record at the same
// boundary as the platform clock, before copying a large heap or reading files.
// captureSession must only encode already parked state; it may not execute the
// guest, send input, or move its clock.
func (session *Session) CaptureCheckpointWithSession(ctx context.Context, captureSession func() ([]byte, error)) (backend.Checkpoint, error) {
	if err := ctx.Err(); err != nil {
		return backend.Checkpoint{}, err
	}
	if session == nil || session.Client == nil || session.Archive == nil || session.archiveIdentity == ([32]byte{}) {
		return backend.Checkpoint{}, fmt.Errorf("KTF checkpoint session is not started")
	}
	if session.cheat != nil && (session.cheat.Freezes().Len() != 0 || len(session.cheat.Patches()) != 0) {
		return backend.Checkpoint{}, fmt.Errorf("KTF checkpoint cannot capture active cheat freezes or patches")
	}
	client := session.Client
	if !client.Run.TryLock() {
		return backend.Checkpoint{}, ErrCheckpointBusy
	}
	defer client.Run.Unlock()
	if client.modalOpen.Load() || len(client.modalLifecycle) != 0 {
		return backend.Checkpoint{}, ErrCheckpointBusy
	}
	now := client.Now()
	var shared []byte
	if captureSession != nil {
		var err error
		shared, err = captureSession()
		if err != nil {
			return backend.Checkpoint{}, err
		}
	}
	// Framebuffer allocation metadata is copied before the heap names its
	// owners. Retain each live weak owner from the same pass that prunes the
	// dead ones so a collection between the copies sees one set of resources.
	owners := heapRootCapture{ids: make(map[*jvm.Object]uint32)}
	if client.runtime != nil {
		client.runtime.collectHostObjectsKeeping(func(object *jvm.Object) { owners.add(object) })
		if owners.err != nil {
			return backend.Checkpoint{}, owners.err
		}
		// A File's position and the store have to agree in the record.
		client.runtime.storeHeldGuestFiles()
	}
	saved, err := client.captureClientStateAt(now)
	runtime.KeepAlive(owners.objects)
	if err != nil {
		return backend.Checkpoint{}, err
	}
	adapters, base, err := captureSaveAdapters(client.SaveStore)
	if err != nil {
		return backend.Checkpoint{}, err
	}
	// A slot carries no save, so a load has to find the saves in a store. A
	// session that has none could be captured and never loaded.
	if base == nil {
		return backend.Checkpoint{}, fmt.Errorf("KTF checkpoint requires a save store")
	}
	layout := uint32(graphicsContextHandset)
	if client.runtime != nil && client.runtime.LegacyGraphicsContext {
		layout = 0
	}
	baseState := sessionCheckpointState{Version: sessionCheckpointVersion, TimerLimit: checkpointTimerLimit(session.options),
		DisableAuthentication: session.options.DisableAuthentication, Client: saved, Adapters: adapters, GraphicsContext: layout,
		WholeFrameFlush: client.WholeFrameFlush, TitleRepaint: client.TitleRepaint}
	var state any = baseState
	if rt := client.runtime; rt != nil {
		if widgets := rt.SnapshotUICText(); widgets.LastHandle != 0 || rt.javaInput.discardUICCarrier {
			visible, bounds := rt.uicText.visible, rt.uicText.bounds
			if rt.UICText(visible) == nil || rt.topCard() == nil {
				visible, bounds = 0, image.Rectangle{}
			}
			state = sessionCheckpointWithUIC{Version: sessionCheckpointUICVersion, Session: baseState,
				UICText: widgets, VisibleUICText: visible, VisibleUICBounds: bounds,
				UICWidgetModes: rt.uicText.widgetModes, DiscardJavaUICCarrier: rt.javaInput.discardUICCarrier}
		}
	}
	record, err := backend.EncodeCheckpointRecord(state)
	if err != nil {
		return backend.Checkpoint{}, err
	}
	if err := ctx.Err(); err != nil {
		return backend.Checkpoint{}, err
	}
	return backend.Checkpoint{Identity: session.archiveIdentity, Variant: checkpointVariant(client), Session: shared, Runtime: record}, nil
}

// PreparedSession owns a fully validated, dormant replacement. It was built on
// a placeholder store that answers nothing and is cut off from every output
// until Commit succeeds. The caller must Discard it when abandoning a load;
// Discard after successful Commit is harmless.
type PreparedSession struct {
	session     *Session
	activation  clientActivation
	adapters    saveAdapterState
	placeholder *backend.DetachedSaveStore
}

// PreparationStoreCalls reports how many save store calls validation made
// against its placeholder, and the first of them. Validation is meant to make
// none: the saves are read when the load commits, from the live store.
func (prepared *PreparedSession) PreparationStoreCalls() (int, string) {
	if prepared == nil || prepared.placeholder == nil {
		return 0, ""
	}
	return prepared.placeholder.Calls(), prepared.placeholder.FirstCall()
}

// Speed exposes the validated guest pace so the shared session can check its
// repeat clock before committing saves. It does not grant any worker execution.
func (prepared *PreparedSession) Speed() float64 {
	if prepared == nil || prepared.session == nil {
		return 0
	}
	return prepared.session.Speed()
}

// PrepareSessionCheckpoint opens the original archive and reconstructs a Java
// or earlier-module session without running entry, initialization or startApp.
// It reads no save: options.SaveStore and options.SaveRoot are ignored, and the
// live store reaches the restored runtime only as an argument of Commit. The
// caller checks the envelope before calling and retains exclusive ownership of
// the save directory through Commit. Native packages use a separate runtime.
func PrepareSessionCheckpoint(archive []byte, checkpoint backend.Checkpoint, options SessionOptions) (*PreparedSession, error) {
	identity := backend.SaveIdentity(archive)
	if checkpoint.Identity != identity {
		return nil, backend.ErrCheckpointIdentity
	}
	opened, err := Open(archive)
	if err != nil {
		return nil, err
	}
	return prepareSessionCheckpoint(opened, identity, checkpoint, options)
}

func prepareSessionCheckpoint(archive *Archive, identity [32]byte, checkpoint backend.Checkpoint, options SessionOptions) (*PreparedSession, error) {
	if checkpoint.Identity != identity {
		return nil, backend.ErrCheckpointIdentity
	}
	if checkpoint.Variant != backend.CheckpointKTFJava && checkpoint.Variant != backend.CheckpointKTFModule {
		return nil, backend.ErrCheckpointVersion
	}
	record, err := decodeSessionCheckpoint(checkpoint.Runtime)
	if err != nil {
		return nil, err
	}
	saved := record.Session
	if saved.TimerLimit != checkpointTimerLimit(options) || saved.DisableAuthentication != options.DisableAuthentication {
		return nil, fmt.Errorf("KTF checkpoint was taken under another timer limit or authentication setting: %w", backend.ErrCheckpointVersion)
	}
	// The adapter record is checked here, where nothing is read, and built
	// when the load commits, where the store is.
	if err := saved.Adapters.validate(); err != nil {
		return nil, err
	}
	prepared := &PreparedSession{adapters: saved.Adapters, placeholder: backend.NewDetachedSaveStore()}
	detached := options
	detached.SaveStore, detached.SaveRoot = prepared.placeholder, ""
	detached.AudioSink, detached.FrameSink = nil, backend.FrameSink{}
	client, err := restoreSessionClientForActivation(archive, saved.Client, detached, &prepared.activation)
	if err != nil {
		return nil, err
	}
	if checkpoint.Variant != checkpointVariant(client) {
		client.StopThreads()
		return nil, backend.ErrCheckpointVersion
	}
	if client.runtime != nil {
		client.runtime.LegacyGraphicsContext = saved.GraphicsContext != graphicsContextHandset
		if client.revision.Has(compatibility.KTFDialCheckpoint) {
			if err := client.runtime.restoreOfflineDial(); err != nil {
				client.StopThreads()
				return nil, err
			}
		}
	}
	if record.Version >= 5 {
		if client.runtime == nil {
			client.StopThreads()
			return nil, fmt.Errorf("%w: KTF checkpoint has UIC widgets without a runtime", backend.ErrCheckpointDamaged)
		}
		if err := client.runtime.RestoreUICText(record.UICText); err != nil {
			client.StopThreads()
			return nil, fmt.Errorf("%w: %v", backend.ErrCheckpointDamaged, err)
		}
		if record.VisibleUICText != 0 && (client.runtime.UICText(record.VisibleUICText) == nil || client.runtime.topCard() == nil) {
			client.StopThreads()
			return nil, fmt.Errorf("%w: KTF checkpoint has invalid UIC text ownership", backend.ErrCheckpointDamaged)
		}
		if !record.VisibleUICBounds.Empty() {
			width, height := client.ScreenSize()
			if record.VisibleUICText == 0 || !record.VisibleUICBounds.In(image.Rect(0, 0, width, height)) {
				client.StopThreads()
				return nil, fmt.Errorf("%w: KTF checkpoint has invalid visible UIC text bounds", backend.ErrCheckpointDamaged)
			}
			client.runtime.uicText.bounds = record.VisibleUICBounds
		}
		client.runtime.uicText.visible, client.runtime.uicText.widgetModes = record.VisibleUICText, record.UICWidgetModes
		client.runtime.javaInput.discardUICCarrier = record.DiscardJavaUICCarrier
	}
	client.WholeFrameFlush, client.TitleRepaint = saved.WholeFrameFlush, saved.TitleRepaint
	prepared.session = &Session{Archive: archive, Client: client, options: options, archiveIdentity: identity}
	return prepared, nil
}

// An older slot can already be past MC_netConnect. This revision leaves
// request 1 set when the refused socket times out during operation 31.
// The detached client owns these words. No code or save file is changed.
func (rt *initializationRuntime) restoreOfflineDial() error {
	const (
		request   = 0x22487c
		operation = 0x2129dc
		mode      = 0x22481c
		socket    = 0x223fbc
		failed    = 0x22485c
		busy      = 0x224884
	)
	for _, check := range [...]struct{ address, want uint32 }{
		{request, 1}, {operation, 31}, {mode, 3}, {failed, 0}, {socket, 0xffffffff},
	} {
		value, err := rt.ReadWord(check.address)
		if err != nil || value != check.want {
			return err
		}
	}
	active, err := rt.ReadWord(busy)
	if err != nil {
		return err
	}
	switch active {
	case 1:
		// Let the guest's next poll close the connection and show its notice.
		return rt.WriteWord(failed, 1)
	case 0:
		// The timeout already closed it. Complete the missed request reset.
		return rt.WriteWord(request, 0)
	}
	return nil
}

func (prepared *PreparedSession) Discard() {
	if prepared == nil || prepared.session == nil {
		return
	}
	prepared.session.Client.StopThreads()
	*prepared = PreparedSession{}
}

// ValidateSaves reads the prepared runtime's open storage objects and leaves
// it detached from the live store.
func (prepared *PreparedSession) ValidateSaves(live backend.SaveStore) error {
	client := prepared.session.Client
	defer func() { client.SaveStore = prepared.placeholder }()
	return client.bindRestoredStorage(prepared.adapters, live)
}

// Commit publishes the restored runtime over the live save store and replaces
// no save. previous is the running session being displaced, or nil for a load
// into a fresh process. A failure leaves previous running and the saves as
// they were.
//
// The order is what keeps the title's own saves first:
//
//  1. What can be refused without the store is refused.
//  2. The restored runtime is bound to the store: its adapters are built over
//     it and every storage object the record names is filled from it. Only
//     reads are made, and a save that cannot be read refuses the load here.
//  3. The displaced runtime has nothing to store. Every write it took was
//     stored before the call that made it returned, and with its run lock
//     held no call is in progress.
//  4. The displaced runtime is cut off and the restored one adopted. Nothing
//     in this step can fail: the displaced workers unwind against a store of
//     their own with outputs detached, without invoking destroyApp.
func (prepared *PreparedSession) Commit(ctx context.Context, previous *Session, live backend.SaveStore) (*Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if prepared == nil || prepared.session == nil {
		return nil, fmt.Errorf("KTF checkpoint replacement is not prepared")
	}
	if live == nil {
		return nil, fmt.Errorf("KTF checkpoint load requires a save store")
	}
	var old *Client
	if previous != nil {
		if previous.Client == nil || previous.archiveIdentity != prepared.session.archiveIdentity {
			return nil, backend.ErrCheckpointIdentity
		}
		old = previous.Client
		if !old.Run.TryLock() {
			return nil, ErrCheckpointBusy
		}
	}
	// The running client's lock is given back on every way out, a panic
	// among them: a session that failed here is closed by its Host, and its
	// close takes this lock.
	locked := old != nil
	unlock := func() {
		if locked {
			locked = false
			old.Run.Unlock()
		}
	}
	defer unlock()
	client := prepared.session.Client
	if err := client.bindRestoredStorage(prepared.adapters, live); err != nil {
		unlock()
		return nil, fmt.Errorf("KTF checkpoint load: %w", err)
	}
	// A displaced worker can still issue a storage call while it unwinds, and
	// one that does not unwind in time can issue one later. It gets a store of
	// its own, so nothing it does reaches the saves the restored runtime now
	// reads.
	sink, err := backend.NewMemorySaveStore(nil)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		// The restored runtime goes back to answering nothing: it is not
		// adopted, and what is discarded must not hold the saves.
		client.SaveStore = prepared.placeholder
		unlock()
		return nil, err
	}
	// Nothing after this point can fail.
	client.runtime.restoredStorage = nil
	if old != nil {
		old.SaveStore, old.FrameSink = rebaseSaveAdapters(old.SaveStore, sink), backend.FrameSink{}
		old.Audio.SetSink(nil)
		unlock()
		old.StopThreads()
		previous.Client, previous.cheat, previous.cheatConsole = nil, nil, nil
	}
	session := prepared.session
	session.options.SaveStore, session.options.SaveRoot = live, ""
	prepared.activation.activate()
	session.Client.FrameSink = session.options.FrameSink
	session.Client.Audio.SetSink(session.options.AudioSink)
	*prepared = PreparedSession{}
	return session, nil
}

// ResumeCheckpointOutput is called after the Host resets its previous device
// output and queues. Construction and adoption themselves stay silent.
func (session *Session) ResumeCheckpointOutput() {
	if session != nil && session.Client != nil {
		session.Client.Audio.ResumeOutput()
	}
}
