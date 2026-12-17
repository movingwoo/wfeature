package webhost

import (
	"context"

	"github.com/movingwoo/wfeature/internal/session"
)

// A command moved out of the socket channel to wait for a guest boundary
// still owns its slot. Only the reader reserves slots. The session owner
// returns them when it takes a command for dispatch.
type commandQueue struct {
	commands chan clientMessage
	slots    chan struct{}
	deferred []clientMessage
}

func newCommandQueue(limit int) commandQueue {
	return commandQueue{commands: make(chan clientMessage, limit), slots: make(chan struct{}, limit)}
}

func (r *sessionRunner) enqueueCommand(ctx context.Context, m clientMessage) bool {
	select {
	case <-ctx.Done():
		return false
	case <-r.stop:
		return false
	case r.slots <- struct{}{}:
		// A slot also guarantees space in commands. The reader is the
		// sole sender and closes the channel only after this returns.
		r.commands <- m
		return true
	}
}

func (r *sessionRunner) dispatch(ctx context.Context, m clientMessage) {
	<-r.slots
	r.handle(ctx, m)
}

func (r *sessionRunner) dispatchDeferred(ctx context.Context) {
	m := r.deferred[0]
	r.deferred[0] = clientMessage{}
	r.deferred = r.deferred[1:]
	r.dispatch(ctx, m)
}

// A key or touch may wait for its guest handler while the host cancels
// an editor or requests the next audio snapshot. Every other command is
// a barrier, including opening an editor, changing the timeline or owner,
// and taking a checkpoint. No command may pass a barrier.
func (r *sessionRunner) inputEvent(m clientMessage) bool {
	if m.Epoch != r.outputEpoch.Load() {
		return false
	}
	switch m.Kind {
	case clientKey:
		return m.Action == session.KeyPress || m.Action == session.KeyRelease
	case clientPointer:
		return m.Action == session.PointerPress || m.Action == session.PointerRelease || m.Action == session.PointerDrag
	default:
		return false
	}
}

func (r *sessionRunner) requestAudioReset() {
	if r.soundTiming && r.game != nil {
		r.audioNeedsReset = true
		r.audioDefinitions.dropped()
	}
}

// serveControl runs on the session owner while a platform can still hold
// its locks. Never wait for the socket writer here. A full output queue
// leaves the command intact for ordinary dispatch at the next boundary.
func (r *sessionRunner) serveControl(ctx context.Context, m clientMessage) bool {
	if m.Kind != clientAudioResume && !(m.Kind == clientText && m.Action == "cancel") {
		return false
	}
	if m.Epoch != r.outputEpoch.Load() || !r.authorized(ctx) {
		return false
	}
	if m.Kind == clientAudioResume {
		r.requestAudioReset()
		return true
	}
	reply, ok := r.encodeText(serverMessage{Kind: serverResult, ID: m.ID})
	if !ok {
		return false
	}
	select {
	case r.outText <- reply:
		r.cancelTextInput(m.Edit)
		return true
	default:
		return false
	}
}

func (r *sessionRunner) inputContext(ctx context.Context) context.Context {
	input := r.game.NewInputContext(r.gameCtx)
	if input == nil {
		return r.gameCtx
	}
	// Bound work across all yields of this call, even if the reader keeps
	// supplying host controls. The guest must always get its next slice.
	remaining := commandBuffer
	input.Ready = func() bool {
		if remaining == 0 || len(r.commands) == 0 {
			return false
		}
		n := len(r.deferred)
		return n == 0 || r.inputEvent(r.deferred[n-1])
	}
	poll := func() {
		if !input.Ready() {
			return
		}
		for n := min(remaining, len(r.commands)); n > 0; n-- {
			if ctx.Err() != nil || r.stopRequested() {
				// The game can outlive this connection. Stop offering
				// early turns for commands we can no longer dispatch.
				remaining = 0
				return
			}
			remaining--
			m := <-r.commands
			if r.serveControl(ctx, m) {
				<-r.slots
				continue
			}
			r.deferred = append(r.deferred, m)
			if !r.inputEvent(m) {
				return
			}
		}
	}
	input.Yield = poll
	input.Pending = func() bool {
		return len(r.deferred) > 0 || len(r.commands) > 0 || ctx.Err() != nil || r.stopRequested()
	}
	input.QueueKeys = func(room int) {
		poll()
		// This window is offered only where key delivery appends to
		// a platform queue. No guest callback is active here.
		for room > 0 && len(r.deferred) > 0 && r.deferred[0].Kind == clientKey &&
			r.inputEvent(r.deferred[0]) && ctx.Err() == nil && !r.stopRequested() {
			room--
			r.dispatchDeferred(ctx)
		}
	}
	return input
}
