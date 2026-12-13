package session

import "context"

// InputContext belongs to one synchronous Tick, SendKey or SendPointer.
// Yield may service only host state. QueueKeys may submit up to room keys
// between native event handlers. Pending includes already queued keys.
// It ends a batch between rounds and skips empty key windows.
type InputContext struct {
	context.Context
	// Ready cheaply checks for waiting input. A nil check requests a turn
	// at every execution boundary if the host supplied a Yield callback.
	Ready     func() bool
	Yield     func()
	QueueKeys func(room int)
	Pending   func() bool
}

// NewInputContext returns nil after a session has closed.
// Pass the result directly to the call. The adapter unwraps the original
// game context before handing it to guest workers.
func (s *Session) NewInputContext(ctx context.Context) *InputContext {
	if s.engine == nil {
		return nil
	}
	return &InputContext{Context: ctx}
}

func takeInputPoll(ctx context.Context) (context.Context, InputContext) {
	if scoped, ok := ctx.(*InputContext); ok {
		return scoped.Context, *scoped
	}
	return ctx, InputContext{}
}
