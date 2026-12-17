package session

import (
	"context"
	"errors"
	"iter"
	"runtime"
	"time"
)

// foregroundSlice is a target for returning to the owner, independent of
// guest time, the instruction ceiling and the host's service round budget.
// A native platform call can run longer than a slice.
const foregroundSlice = 2 * time.Millisecond

// ErrCallInProgress rejects an attempt to enter a suspended game. Only
// enqueueing keys between event handlers is allowed during a host turn.
var ErrCallInProgress = errors.New("session: foreground call in progress")

type boundary struct {
	expired  bool
	keySlots int
}

// pullCall preserves the live interpreter stack, including nested platform
// calls. Only one side runs at a time. A request to the owner suspends the
// operation until next resumes it at the instruction following the yield.
// Never install a suspension callback on a background worker.
func pullCall(host *InputContext, run func(context.Context)) (next func() (boundary, bool), stop func()) {
	return iter.Pull(func(suspend func(boundary) bool) {
		deadline := time.Now().Add(foregroundSlice)
		active := true
		giveBack := func(room int) {
			if !active {
				return
			}
			expired := !time.Now().Before(deadline)
			// A queue window can consume a key already deferred by Yield,
			// even when Ready reports an empty receive channel.
			if !expired && room > 0 && host.Pending != nil && !host.Pending() {
				return
			}
			if !expired && room == 0 {
				ready := host.Yield != nil
				if host.Ready != nil {
					ready = host.Ready()
				}
				if !ready {
					return
				}
			}
			active = suspend(boundary{expired: expired, keySlots: room})
			deadline = time.Now().Add(foregroundSlice)
		}
		input := &InputContext{Context: host.Context, Pending: host.Pending, Yield: func() { giveBack(0) }}
		if host.QueueKeys != nil {
			input.QueueKeys = func(room int) {
				if room > 0 {
					giveBack(room)
				}
			}
		}
		run(input)
	})
}

func (s *Session) foreground(ctx context.Context, run func(context.Context) error) (err error) {
	if s.inFlight {
		return ErrCallInProgress
	}
	host, ok := ctx.(*InputContext)
	if !ok {
		return run(ctx)
	}
	s.inFlight = true
	defer func() {
		s.inFlight = false
		s.keySlots = 0
		if s.closePending {
			s.closePending = false
			s.Close()
		}
	}()
	next, stop := pullCall(host, func(input context.Context) { err = run(input) })
	defer stop()
	for {
		b, more := next()
		if !more {
			return err
		}
		if b.expired {
			// Let other sessions and the socket reader run even if this
			// client has nothing waiting in its own queue.
			runtime.Gosched()
		}
		if b.keySlots > 0 {
			s.keySlots = b.keySlots
			host.QueueKeys(b.keySlots)
			s.keySlots = 0
		} else if host.Yield != nil {
			host.Yield()
		}
	}
}
