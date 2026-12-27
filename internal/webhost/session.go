package webhost

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/movingwoo/wfeature/internal/accounts"
	"github.com/movingwoo/wfeature/internal/audio/smaf"
	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/cheat"
	"github.com/movingwoo/wfeature/internal/session"
	"github.com/movingwoo/wfeature/internal/wsproto"
)

// A session runs the emulator here, on the server, and sends the phone
// pictures. That is the whole point of this file: the page used to emulate for
// itself, and measured fifteen times slower on a phone than on a desktop for
// reasons that were Go's WebAssembly backend rather than the emulator, so the
// only way a phone plays at full speed is for it to stop emulating. Natively a frame costs a few percent of
// one core, and a finished frame is small enough that a home network carries
// twenty a second.
//
// One connection owns control of at most one game. A game survives disconnects
// in the server's retained set; another tab takes control only when requested.

const (
	// tickBudget is how much guest execution one pass covers. A service round
	// cannot be cut short, so this bounds how many rounds are started rather
	// than how long one takes.
	//
	// The browser uses eight milliseconds because its Host shares a thread
	// with drawing the page, and a longer entry is a longer freeze. Nothing
	// here shares anything: the emulator has its own goroutine and the frames
	// are encoded on another. What the budget still buys is a bound on how
	// long a key waits behind a busy game, which is why it is not simply
	// removed.
	//
	// It matters that it is not too small. An entry that stops on its budget
	// is read by the platform as saturation — the Host used more time than the
	// guest's schedule left it — and that reading is what makes a session give
	// up frames to keep the game's logic on time. In a browser it is true. On
	// a server that re-enters immediately and for free, a budget-capped entry
	// says nothing except that the budget is small, so a budget short enough
	// to cut ordinary entries would have the session dropping frames on a
	// machine with a core to spare. Thirty-two milliseconds is under one frame
	// of input delay at the rate these games run, and long enough that an
	// entry normally ends where it should: at the guest parking.
	tickBudget = 32 * time.Millisecond

	// commandBuffer is how many messages from the page may queue while the
	// emulator is inside a tick. A burst can fill every slot while a
	// handler is busy. The reader waits for space so the release after
	// that burst still reaches the game.
	commandBuffer = 64

	// statsInterval is how often the page is told what the session costs.
	statsInterval = 2 * time.Second

	// maxSessionMessage bounds a message from the page. Everything it sends is
	// a handful of fields; a cheat table load is the largest and is still
	// small.
	maxSessionMessage = 1 << 20

	// outboundBuffer is how many finished messages may wait for the socket.
	// Nothing but audio arrives fast enough to fill it, and a backlog deeper
	// than this is a connection that has stopped rather than one that is
	// behind.
	outboundBuffer = 64

	// writeTimeout bounds one write to the page. A phone that goes into a
	// tunnel stops reading without closing anything, and a socket with no
	// deadline on it waits for that forever — holding the last frame, and
	// every message queued behind it, until the operating system gives up
	// minutes later. Ten seconds is far longer than any write here takes and
	// far shorter than that.
	writeTimeout = 10 * time.Second
)

// outboundMessage is one thing on its way to the page. Text and pictures share
// a writer because they share a socket: two goroutines writing to one
// connection serialise on its write mutex anyway, and the one that loses is
// whichever asked second — which used to be the emulator. See writeMessages.
type outboundMessage struct {
	text   string
	binary []byte
	// audio marks sound, which may wait a moment for the picture of the same
	// tick so that both leave in one write; see writeMessages.
	audio bool
	// A forced picture must follow the lifecycle messages already queued
	// for it, so a reconnecting page can accept its only unchanged frame.
	redraw   bool
	epoch    uint64
	timeline bool
}

// serveSession upgrades the connection and runs one game on it.
func (s *Server) serveSession(writer http.ResponseWriter, request *http.Request, login accounts.Login) {
	ctx := request.Context()
	if s.accounts != nil {
		live, release, err := s.watchLogin(ctx, login)
		if err != nil {
			s.accountError(writer, err)
			return
		}
		defer release()
		ctx = live
	}
	upgrader := wsproto.Upgrader{MaxMessageSize: maxSessionMessage}
	connection, err := upgrader.Accept(writer, request)
	if err != nil {
		// Accept has already answered the request; there is nothing to add.
		s.logger.Debug("session upgrade refused", "error", err)
		return
	}
	defer connection.Close()
	if s.accounts != nil {
		// Revoke the transport even if the guest is still finishing a round.
		// The runner parks on its own goroutine at the next guest boundary.
		stop := context.AfterFunc(ctx, func() {
			connection.SetWriteDeadline(time.Now())
			connection.SetReadDeadline(time.Now())
			connection.Close()
		})
		defer stop()
	}

	runner := &sessionRunner{
		server:       s,
		login:        login,
		connection:   connection,
		commandQueue: newCommandQueue(commandBuffer),
		handoffs:     make(chan sessionHandoff),
		done:         make(chan struct{}),
		stop:         make(chan struct{}),
		released:     make(chan struct{}),
		protocol:     negotiatedProtocol(request.URL.Query().Get("protocol")),
		frames:       make(chan pendingFrame, 1),
		frameSettled: make(chan struct{}, 1),
		outText:      make(chan outboundMessage, outboundBuffer),
		outFrames:    make(chan outboundMessage, 1),
		writerDone:   make(chan struct{}),
	}
	runner.webp = negotiatedWebP(runner.protocol, request.URL.Query().Get("pictures"))
	runner.soundOwnership = request.URL.Query().Get("sound") == "owned"
	runner.soundResume = request.URL.Query().Get("sound") == "resume"
	runner.soundOwnership = runner.soundOwnership || runner.soundResume
	runner.soundTiming = request.URL.Query().Get("timing") == "1" && runner.soundResume
	runner.soundPCM = negotiatedPCM(request.URL.Query().Get("pcm"), runner.soundOwnership)
	runner.soundWavePhase = negotiatedWavePhase(request.URL.Query().Get("phase"), runner.soundOwnership)
	runner.soundVoice = negotiatedStreamFeature(request.URL.Query().Get("voice"), runner.soundOwnership, runner.protocol)
	runner.audioDefinitions.compactVoice = runner.soundVoice && request.URL.Query().Get("compactvoice") == "1"
	runner.soundWaveVelocity = negotiatedStreamFeature(request.URL.Query().Get("wavevelocity"), runner.soundOwnership, runner.protocol)
	runner.run(ctx)
}

// pendingFrame is one finished picture on its way to the page. It carries its
// own copy of the pixels: the session's buffer is overwritten by the next
// tick, and the encoder runs on another goroutine.
type pendingFrame = backend.FrameUpdate

type sessionRunner struct {
	login         accounts.Login
	instance      *gameInstance // guarded by parkedMu
	startApproval *startApproval
	admitted      bool // Protected by Server.parkedMu.
	// admittedAs is the label of the game this runner was admitted with. The
	// runner's own copy is label; this one is the server's, for naming a
	// runner it reports on from outside the runner's goroutine. Protected by
	// Server.parkedMu.
	admittedAs string
	server     *Server
	connection *wsproto.Conn

	handoffs chan sessionHandoff
	done     chan struct{}
	// stop is closed by a stopping server when this runner has a game, and
	// released is closed by the runner once it holds none and will take no
	// other. The first is how the server asks for a game to be closed without
	// touching it and the second is what it waits for before the process
	// ends; see Server.CloseSessions.
	stop          chan struct{}
	released      chan struct{}
	connectionCtx context.Context
	heldKeys      map[int32]struct{}
	heldPointer   *clientMessage
	textInput     *backend.TextInput
	textInputGame *session.Session
	textInputID   uint64
	commandQueue
	frames chan pendingFrame
	// protocol is what the page asked for when it connected; an older page
	// keeps receiving complete PNGs and JSON sound. See frame_patch.go.
	protocol int
	// soundOwnership enables independent clip events in either audio protocol.
	soundOwnership bool
	soundResume    bool // Envelope ages require a newer page than ownership alone.
	soundTiming    bool // Presentation timestamps are negotiated independently.
	soundPCM       bool // PCM channel controls require an explicitly capable page.
	soundWavePhase bool // Fractional PCM offsets require an explicitly capable page.
	soundVoice     bool // A sound's own FM voices require an explicitly capable page.
	// A stream wave's velocity sets its level only on a page that asked.
	soundWaveVelocity bool
	legacyAudio       legacyAudioState
	audioNeedsReset   bool
	// audioSentAt is when the last sound message was queued. A batch that
	// holds only its frontier waits for clockOnlyInterval after it.
	audioSentAt time.Time
	// webp is whether the page asked for its pictures as lossless WebP.
	webp bool
	// encoding is set while the encoder holds a picture, and frameSettled is
	// poked each time it lets one go. The writer reads both to decide whether
	// the sound it holds is worth a moment's wait for its picture.
	encoding     atomic.Bool
	outputEpoch  atomic.Uint64
	frameSettled chan struct{}
	// audioDefinitions is what this connection's page holds of the sounds
	// sent so far. It belongs to the connection, not the game: a page that
	// reconnects starts with nothing.
	audioDefinitions audioDefinitions

	// outText and outFrames are what the writer goroutine drains. They are
	// separate because their backlogs mean opposite things. Text is small and
	// mostly droppable, so a queue of it is cheap and worth keeping; a queue
	// of pictures is stale by the time it goes out, and a phone that is behind
	// is made later still by receiving it. One slot means the encoder blocks
	// on the second frame, which is what pushFrame is already reading when it
	// drops one — so the backpressure arrives where the session already knows
	// how to answer it.
	outText   chan outboundMessage
	outFrames chan outboundMessage
	// writerDone is closed when the writer goroutine has gone, so a send that
	// cannot be dropped waits for the socket rather than forever.
	writerDone chan struct{}

	game      *session.Session
	label     string
	platform  string
	presented uint64
	// forceFrame survives a full frame queue until an explicit redraw is
	// accepted. A static game may never flush again to retry it for us.
	forceFrame bool
	// saveDirectory is the claim this session holds on the game's saves for
	// as long as it has the game; see saveclaim.go. Empty for a game with no
	// saves of its own.
	saveDirectory string

	// vibrationRequest is the last request number this session has sent on.
	// It is what turns the core's standing request into one message per
	// request; see flushVibration. It is reset with the game rather than kept,
	// because a new game's first request is one this page has not seen.
	vibrationRequest uint64

	// started is what the page was told when the game came up, kept so a page
	// that reconnects can be told the same thing without the game restarting.
	started startedMessage
	// token is the browser capability naming its current game; see resume.go.
	token string

	// gameCtx is the running game's own lifetime, and it is deliberately not
	// this connection's. A guest thread parks inside a Go call that captured
	// the context it was last granted a slice under, so a session ticked with
	// the socket's context dies the moment the socket does — with
	// `context canceled` surfacing from inside guest code on the next tick,
	// which is exactly the tick a resumed game takes. The game's context ends
	// when the game does: gameCancel runs when it is closed, and never when
	// its page merely goes away.
	gameCtx    context.Context
	gameCancel context.CancelFunc

	// postMortem is the report composed at the moment a game died, kept
	// because the diagnostics go with the session when it is closed. A game
	// that exits on its first tick is exactly the one worth a report, and
	// asking for one afterwards used to answer "no game is running".
	postMortem string

	audio *audioCollector

	// stats accumulate between the reports sent to the page. The page cannot
	// measure any of this itself any more — the emulator is not in it.
	//
	// sent, frameBytes, written and shed are counted by the writer goroutine
	// and read by the emulator's, so they are atomic; the rest never leave the
	// emulator loop.
	sent       atomic.Uint64
	frameBytes atomic.Uint64
	// written is every byte handed to the socket, framing included.
	written atomic.Uint64
	// shed counts droppable messages thrown away because the connection was
	// behind. It is the difference between a session the host cannot keep up
	// with and one the link cannot: the first shows in the tick cost and the
	// second shows here.
	//
	// It is two counters because it answers two questions. The page is shown a
	// rate, so its window is emptied every time one is sent; the session report
	// is a post-mortem and wants the whole run, and reading the window for it
	// answered with however little had been shed since the last report -- a
	// session that shed thousands early and none lately said zero.
	shed       atomic.Uint64
	shedTotal  atomic.Uint64
	skipped    uint64
	ticks      uint64
	tickTotal  time.Duration
	statsSince time.Time
	// guestSince is the guest clock at the start of the stats window, and
	// guestMarked says whether there is one to compare against — a game that
	// has just started or restarted has a clock that begins again at zero.
	guestSince  time.Duration
	guestMarked bool
}

func (r *sessionRunner) run(parent context.Context) {
	defer close(r.done)
	ctx, cancel := context.WithCancel(parent)
	r.connectionCtx = ctx
	defer cancel()

	var waiting sync.WaitGroup
	waiting.Add(3)
	go func() { defer waiting.Done(); r.readCommands(cancel) }()
	go func() { defer waiting.Done(); r.writeFrames(ctx) }()
	go func() { defer waiting.Done(); r.writeMessages(ctx, cancel) }()

	r.send(serverMessage{Kind: serverReady, Profile: r.server.profile})
	r.loop(ctx)

	// A game still running here is one whose page went away rather than one
	// that ended: the loop only returns with a game in hand when the socket
	// closed under it. That game is parked instead of closed, so a phone that
	// backgrounded the page has something to come back to; see resume.go.
	// Everything else — a game that exited, a game the page stopped — has
	// already cleared this and is not parked.
	if r.game != nil {
		r.park()
	}
	// This runner holds no game now and its loop will take no other, which is
	// what a stopping server waits for before the process ends; see
	// Server.CloseSessions. It is said before the socket is touched, so a page
	// that has stopped reading cannot hold the server's exit up.
	close(r.released)
	close(r.frames)
	// The loop returns once the socket is already gone, or once a stopping
	// server has had it close its game. Neither leaves anyone to finish
	// writing to: the first has no reader, and for the second the socket
	// closing is itself the message, which a page reads as the server going
	// away. So cancelling here releases the encoder and the writer from
	// whatever they were waiting on rather than discarding a message someone
	// is still reading.
	cancel()
	_ = r.connection.Close()
	waiting.Wait()
}

// readCommands turns the page's messages into commands. It runs on its own
// goroutine because the emulator loop is usually inside guest code, and a key
// that arrives then has to be waiting when the loop next looks.
func (r *sessionRunner) readCommands(cancel context.CancelFunc) {
	defer cancel()
	defer close(r.commands)
	for {
		text, err := r.connection.ReadText()
		if err != nil {
			if !errors.Is(err, wsproto.ErrClosed) {
				r.server.logger.Debug("session read ended", "error", err)
			}
			return
		}
		var message clientMessage
		if err := decodeClientMessage(text, &message); err != nil {
			r.send(serverMessage{Kind: serverError, Message: err.Error()})
			continue
		}
		// Liveness answers bypass guest dispatch once decoded. A full
		// queue can still back up the socket before we read the ping.
		if message.Kind == clientPing {
			r.send(serverMessage{Kind: serverResult, ID: message.ID})
			continue
		}
		// Dropping the newest message here could strand a key or touch
		// after its press has been accepted. Keep the reader on this
		// command until there is room, preserving checkpoint order too.
		if !r.enqueueCommand(r.connectionCtx, message) {
			return
		}
	}
}

// pngBuffers holds the compressor a PNG encode needs, so that encoding a
// stream of frames stops allocating one per frame.
//
// A game presents a picture twenty-odd times a second for as long as it is
// played, and png.Encoder builds a fresh zlib writer for every Encode call
// without this: 1.25 MB and thirty allocations a frame, measured on a 240x320
// frame, against 8 KB and none with it. That garbage is collected on the
// machine that is also running the emulator, so it is the guest's time it
// costs. The pool is shared across sessions because the buffers are
// interchangeable and a household server runs few sessions at once.
//
// It is the shape png.EncoderBufferPool asks for. Encoded bytes are identical
// either way — the pool holds scratch space, not state.
type pngBufferPool struct{ pool sync.Pool }

func (p *pngBufferPool) Get() *png.EncoderBuffer {
	buffer, _ := p.pool.Get().(*png.EncoderBuffer)
	return buffer
}

func (p *pngBufferPool) Put(buffer *png.EncoderBuffer) { p.pool.Put(buffer) }

var pngBuffers = &pngBufferPool{}

// writeFrames encodes pictures and hands them to the writer. Encoding is off
// the emulator's goroutine so a slow compression pass costs frames rather than
// guest speed, and the write itself is off it too — see writeMessages for why
// that took a goroutine of its own rather than this one.
func (r *sessionRunner) writeFrames(ctx context.Context) {
	encoder := newPictureEncoder(r.protocol, r.webp)
	epoch := r.outputEpoch.Load()
	var previous pendingFrame
	// settle lets the writer know the picture it may be waiting for is not
	// coming, or has gone to it already.
	settle := func() {
		r.encoding.Store(false)
		select {
		case r.frameSettled <- struct{}{}:
		default:
		}
	}
	for frame := range r.frames {
		r.encoding.Store(true)
		if frame.Epoch != r.outputEpoch.Load() {
			settle()
			continue
		}
		if frame.Epoch != epoch {
			epoch = frame.Epoch
			encoder = newPictureEncoder(r.protocol, r.webp)
			previous = pendingFrame{}
		}
		if frame.Scale < 1 {
			frame.Scale = 1
		}
		if !frame.Force && frame.Width == previous.Width && frame.Height == previous.Height &&
			frame.Scale == previous.Scale && bytes.Equal(frame.RGBA, previous.RGBA) {
			settle()
			continue
		}
		// Each queued frame owns its pixels, so the raw picture is kept for
		// the next comparison as it is.
		encoded, err := encoder.encode(frame)
		if failure := encoder.scaleFailure; failure != nil {
			encoder.scaleFailure = nil
			r.server.logger.Warn("frame could not be scaled", "error", failure)
		}
		if err != nil {
			r.server.logger.Warn("frame could not be encoded", "error", err)
			settle()
			continue
		}
		if encoded == nil {
			settle()
			continue
		}
		// Waiting here for the writer is deliberate: it is what makes
		// pushFrame drop the next one rather than queue it.
		select {
		case r.outFrames <- outboundMessage{binary: encoded, redraw: frame.Force, epoch: frame.Epoch, timeline: true}:
			previous = frame
			encoder.accept()
		case <-r.writerDone:
			return
		case <-ctx.Done():
			return
		}
		settle()
	}
}

// loop is the emulator. It owns the session: guest code is not re-entrant, so
// every command that touches it is handled here rather than where it arrived.
func (r *sessionRunner) loop(ctx context.Context) {
	r.statsSince = time.Now()
	for {
		// A stopping server is looked for before a socket that has gone. Both
		// can be true at once, and the game is closed here rather than handed
		// to a server that would only refuse to park it.
		if r.stopRequested() {
			r.stopForServer()
			return
		}
		if ctx.Err() != nil {
			return
		}
		if r.game == nil {
			if len(r.deferred) != 0 {
				r.dispatchDeferred(ctx)
				continue
			}
			// Nothing is running: wait for a command rather than spin.
			select {
			case <-ctx.Done():
				return
			case <-r.stop:
			case handoff := <-r.handoffs:
				r.handoff(handoff)
			case message, ok := <-r.commands:
				if !ok {
					return
				}
				r.dispatch(ctx, message)
			}
			continue
		}

		entered := time.Now()
		progress, err := r.game.Tick(r.inputContext(ctx), tickBudget)
		r.ticks++
		r.tickTotal += time.Since(entered)

		if progress.Flushes != r.presented || r.forceFrame {
			r.presented = progress.Flushes
			r.pushFrame()
		}
		r.flushAudio()
		r.flushVibration()
		r.reportStats()

		if err != nil {
			r.endGame("the game failed: "+err.Error(), true)
			r.send(serverMessage{Kind: serverError, Message: err.Error(), Exited: true})
			continue
		}
		if progress.Exited {
			// **An ending says where it came from.** A game of this era ends
			// itself for ordinary reasons, and a page that reports only "the
			// game exited" leaves its reader unable to tell a quit menu from a
			// title that gave up on its first screen — which is how a working
			// game gets written down as a broken one.
			r.endGame(endedByExit(progress.ExitReason), true)
			r.send(serverMessage{Kind: serverExited, Message: progress.ExitReason})
			continue
		}

		// The guest's own next deadline is what paces the game. Waiting on the
		// command channel rather than sleeping means a key does not have to
		// wait out the guest's idle time to be delivered.
		r.drainCommands(ctx, progress.Wait)
	}
}

// flushVibration sends the guest's vibration request on, once per request.
//
// The core reports a *request* rather than an event — it stands until the guest
// makes another one — so the edge has to be made here, and the request counter
// is what makes it. Comparing the level and duration instead would swallow the
// second of two identical buzzes, which the guest asked for twice on purpose.
//
// A platform whose core does not report vibration answers false and nothing is
// sent, so a Host that cannot tell "not implemented" from "not asked for" never
// arises: both are silence on the wire.
func (r *sessionRunner) flushVibration() {
	if r.game == nil {
		return
	}
	state, ok := r.game.Vibration()
	if !ok || state.Request == r.vibrationRequest {
		return
	}
	r.vibrationRequest = state.Request
	// The whole request travels, including the one that turns the motor off:
	// a level of zero is a thing the guest asked for and the page has to be
	// told about it to stop an indefinite buzz it already started.
	r.sendDroppable(serverMessage{Kind: serverVibrate, Vibrate: &vibrateMessage{
		Level:        state.Level,
		Milliseconds: int(state.Duration / time.Millisecond),
	}})
}

// endedByExit is the cause line for a game that ended itself. The reason is the
// platform's own text, and it is appended rather than replacing the sentence so
// that the reports of every profile still start the same way — a sweep greps
// the first half, a person reads the second.
func endedByExit(reason string) string {
	if reason == "" {
		return "the game exited"
	}
	return "the game exited: " + reason
}

// drainCommands handles everything queued, then waits out the guest's idle
// time if it asked for any.
func (r *sessionRunner) drainCommands(ctx context.Context, wait time.Duration) {
	// Limit each batch even when the reader refills every slot. Check
	// ownership before starting another potentially long guest call.
	for range commandBuffer {
		select {
		case <-ctx.Done():
			return
		case <-r.stop:
			return
		case handoff := <-r.handoffs:
			r.handoff(handoff)
			return
		default:
		}

		switch {
		case len(r.deferred) > 0:
			r.dispatchDeferred(ctx)
		case len(r.commands) > 0:
			// Only the owner receives, so this cannot block.
			r.dispatch(ctx, <-r.commands)
		case wait <= 0:
			return
		default:
			timer := time.NewTimer(wait)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return
			case <-r.stop:
				return
			case <-timer.C:
				return
			case handoff := <-r.handoffs:
				r.handoff(handoff)
				return
			case message, ok := <-r.commands:
				if !ok {
					return
				}
				r.dispatch(ctx, message)
				// A timer may now be due. Let it consume the wake-up
				// key before another press can overwrite it.
				return
			}
		}
		// The command can present a frame or change the next deadline.
		// Finish the queued batch, then tick with the new guest state.
		wait = 0
	}
}

func (r *sessionRunner) authorized(ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}
	if r.login.Token != "" {
		// Other servers can revoke the cookie, and local setup can rebind
		// saves while a picker is open. Authorize at the command boundary.
		login, err := r.server.accounts.Lookup(ctx, r.login.Token)
		if err != nil {
			_ = r.connection.Close()
			return false
		}
		r.login = login
	}
	return true
}

func (r *sessionRunner) handle(ctx context.Context, message clientMessage) {
	if !r.authorized(ctx) {
		return
	}
	if timelineCommand(message.Kind) && message.Epoch != r.outputEpoch.Load() {
		if message.ID != 0 {
			r.send(serverMessage{Kind: serverError, ID: message.ID, Message: "request belongs to a previous timeline"})
		}
		return
	}
	switch message.Kind {
	case clientStart:
		r.startGame(ctx, message)
	case clientResume:
		r.resumeGame(ctx, message)
	case clientQuickSave:
		r.quickSave(ctx, message)
	case clientQuickLoad:
		r.quickLoad(ctx, message)
	case clientAudioResume:
		r.requestAudioReset()
	case clientPark:
		if r.game != nil {
			r.park()
		}
		r.send(serverMessage{Kind: serverResult, ID: message.ID})
	case clientKey:
		if r.game == nil {
			return
		}
		if message.Action == session.KeyPress && len(r.heldKeys) >= 64 {
			if _, held := r.heldKeys[message.Code]; !held {
				return
			}
		}
		switch err := r.game.SendKey(r.inputContext(ctx), message.Action, message.Code); {
		case err == nil:
			if message.Action == session.KeyPress {
				if r.heldKeys == nil {
					r.heldKeys = make(map[int32]struct{})
				}
				r.heldKeys[message.Code] = struct{}{}
			} else if message.Action == session.KeyRelease {
				delete(r.heldKeys, message.Code)
			}
		case errors.Is(err, session.ErrExited):
			// A game that ends on a key press has ended, not failed.
			reason := r.game.ExitReason()
			r.endGame(endedByExit(reason), true)
			r.send(serverMessage{Kind: serverExited, Message: reason})
		default:
			r.send(serverMessage{Kind: serverError, Message: err.Error()})
		}
	case clientPointer:
		if r.game == nil {
			return
		}
		switch err := r.game.SendPointer(r.inputContext(ctx), message.Action, message.X, message.Y); {
		case err == nil:
			if message.Action == "release" {
				r.heldPointer = nil
			} else {
				saved := message
				r.heldPointer = &saved
			}
		case errors.Is(err, session.ErrNoPointer):
			// The page was told at the start whether this game takes a touch,
			// so one arriving here is a page that ignored the answer. It is
			// dropped rather than reported: the alternative is an error rail
			// filling up because somebody rested a thumb on the canvas.
		case errors.Is(err, session.ErrExited):
			reason := r.game.ExitReason()
			r.endGame(endedByExit(reason), true)
			r.send(serverMessage{Kind: serverExited, Message: reason})
		default:
			r.send(serverMessage{Kind: serverError, Message: err.Error()})
		}
	case clientText:
		r.handleTextInput(message)
	case clientSpeed:
		if r.game != nil {
			r.game.SetSpeed(message.Value)
		}
	case clientScale:
		if r.game != nil {
			r.game.SetScale(int(message.Value))
			// The next frame is the magnified one, and the game may not draw
			// again for a while, so the current picture is resent at the new
			// size rather than leaving the page on the old one.
			r.forceFrame = true
			r.pushFrame()
		}
	case clientCheat:
		r.runCheat(message)
	case clientReport:
		r.storeReport(message)
	case clientStop:
		// The numbers are kept even on a deliberate stop, so a report can be
		// asked for once the game is off the screen.
		r.endGame("the page stopped the game", false)
		if message.ID != 0 {
			r.send(serverMessage{Kind: serverResult, ID: message.ID})
		}
	default:
		r.send(serverMessage{Kind: serverError, ID: message.ID,
			Message: fmt.Sprintf("unknown message kind %q", message.Kind)})
	}
}

func (r *sessionRunner) startGame(ctx context.Context, message clientMessage) {
	if message.Token != "" && !validResumeToken(message.Token) {
		r.send(serverMessage{Kind: serverError, ID: message.ID, Message: "invalid browser token"})
		return
	}
	// A start from the quick save that is certain to be refused is refused
	// here, while the game this page is running is still running.
	paths := r.server.pathsFor(r.login.User)
	token := message.Token
	if token == "" {
		var err error
		token, err = newResumeToken()
		if err != nil {
			r.send(serverMessage{Kind: serverError, ID: message.ID, Message: "session token unavailable"})
			return
		}
	}
	shared := r.login.User.ID != ""
	if shared {
		if !r.reserveAccountSlot(message.ID) {
			return
		}
		defer r.server.releaseAccountSlot(r.login.User.ID)
		if reply := r.confirmAccountStart(message); reply != nil {
			r.send(*reply)
			return
		}
	} else {
		if message.QuickLoad && r.game != nil {
			if err := r.server.quickLoadRefusal(ctx, message.Game, paths); err != nil {
				r.send(serverMessage{Kind: serverError, ID: message.ID, Message: r.checkpointRefusal(checkpointStarting, message.Game, err)})
				return
			}
		}
		r.stopGame()
		if !r.server.reserveSession(token, r) {
			r.send(serverMessage{Kind: serverResumed, ID: message.ID, Occupied: true})
			return
		}
		r.token = token
	}
	defer func() {
		if r.game == nil {
			r.stopGame()
		}
	}()

	archive, label, err := r.server.readGameArchive(message.Game)
	if err != nil {
		r.send(serverMessage{Kind: serverError, ID: message.ID, Message: err.Error()})
		return
	}
	prepared, err := session.PrepareArchive(archive)
	if err != nil {
		// A bag of games is the one refusal a person can act on, so it is
		// said the way the rest of this page speaks to them: what the file
		// is, and what to do with it.
		if errors.Is(err, session.ErrArchiveOfArchives) {
			r.send(serverMessage{Kind: serverError, ID: message.ID, Message: r.server.phrase("start.bundle")})
			return
		}
		// A locked package is the other refusal a person can act on, and the
		// one thing they must not be told is that the file is broken: it is
		// whole, and what it needs is a copy that was never locked.
		if errors.Is(err, session.ErrDRMWrapped) {
			r.send(serverMessage{Kind: serverError, ID: message.ID, Message: r.server.phrase("start.locked")})
			return
		}
		r.send(serverMessage{Kind: serverError, ID: message.ID, Message: err.Error()})
		return
	}

	// Two sessions on one save directory overwrite each other silently, so
	// the directory is claimed before anything is started; see saveclaim.go.
	if (message.Width != 0 || message.Height != 0) && !backend.ValidScreen(message.Width, message.Height) {
		r.send(serverMessage{Kind: serverError, ID: message.ID, Message: "invalid screen size"})
		return
	}
	summary := prepared.Summary()
	directory := paths.saveDirectory(summary.Platform, summary.SaveOwner)
	// **A game that has saves of its own is not started without a place to
	// keep them.** An owner saveDirectory refuses would give it no store: it
	// would save as usual, nothing would look wrong, and closing it would lose
	// every bit of progress. Refusing the start is the one answer that loses
	// nothing, and it is said where both the player and the log can see it.
	if directory == "" && summary.SaveOwner != "" {
		r.server.logger.Warn("refused to start a game whose save owner names no directory",
			"game", label, "platform", summary.Platform, "owner", summary.SaveOwner)
		r.send(serverMessage{Kind: serverError, ID: message.ID,
			Message: r.server.phrase("start.bad-owner", "owner", strconv.Quote(summary.SaveOwner))})
		return
	}
	scale := 1
	if message.Value >= 1 && message.Value <= 4 {
		scale = int(message.Value)
	}
	// A screen the page did not ask for is the platform's to choose — the
	// handset the archive says it was packaged for where it says so, and the
	// 240x320 default otherwise; see session.Options — and a size outside
	// what a handset ever had is refused rather than clamped: it would come
	// from a page this server does not serve, and a game started on a screen
	// nothing was drawn for is worse than a game that did not start.
	options := session.Options{
		Logger: r.server.logger,
		Scale:  scale,
		Width:  message.Width,
		Height: message.Height,
		// A debug build is the one that collects a report, and the ordered
		// trace is what it collects.
		TraceLimit: r.server.traceLimit,
	}
	r.server.migrateSaveOwner(summary, paths)
	var checkpoint []byte
	// A confirmed start may evict a parked personal game or a shared
	// controller. Validate the exact bytes to be used before admitting either.
	if message.QuickLoad && message.Confirmation != "" {
		// Read from the destination after any owner migration. The previous
		// controller can still save while this slot is being validated.
		checkpoint, err = loadCheckpointSlot(directory, backend.SaveIdentity(archive))
		if err == nil {
			options.SaveStore = r.server.saveStoreIn(directory)
			err = prepared.ValidateCheckpoint(ctx, checkpoint, options)
		}
		if err != nil {
			r.send(serverMessage{Kind: serverError, ID: message.ID, Message: r.checkpointRefusal(checkpointStarting, label, err)})
			return
		}
	}
	if shared {
		if !r.admitAccountStart(ctx, message, directory, label) {
			return
		}
	} else if !r.admitStart(message, directory, label) {
		return
	}
	r.token = token
	r.saveDirectory = directory

	r.audio = &audioCollector{legacyReplay: !r.soundOwnership, pcmChannels: r.soundPCM, voiceSlots: r.soundVoice}
	// The game's context keeps the request's values and drops its
	// cancellation: what ends this game is closing it, not the page that
	// happened to start it going away.
	r.gameCtx, r.gameCancel = context.WithCancel(context.WithoutCancel(ctx))
	options.SaveStore = r.server.saveStoreIn(directory)
	options.AudioSink = r.audio
	options.FrameUpdates = r.frames
	options.FrameEpoch = r.outputEpoch.Load()
	var started *session.Session
	if message.QuickLoad {
		if checkpoint == nil {
			checkpoint, err = loadCheckpointSlot(directory, backend.SaveIdentity(archive))
		}
		if err == nil {
			started, err = prepared.RestoreCheckpoint(r.gameCtx, checkpoint, options)
		}
	} else {
		started, err = prepared.Start(r.gameCtx, options)
	}
	if err != nil {
		r.gameCancel()
		r.gameCancel = nil
		r.server.releaseSaveDirectory(r.saveDirectory)
		r.saveDirectory = ""
		// **A guest that ended itself inside its own start has ended.** There
		// is no game to hand back either way, so the answer is still the one
		// that settles the request the page is waiting on — what changes is
		// that the page is told this was an ending. See session.ErrExited.
		text := err.Error()
		if message.QuickLoad {
			text = r.checkpointRefusal(checkpointStarting, label, err)
		}
		r.send(serverMessage{
			Kind:    serverError,
			ID:      message.ID,
			Message: text,
			Exited:  errors.Is(err, session.ErrExited),
		})
		return
	}
	r.game = started
	if r.login.User.ID != "" {
		r.server.parkedMu.Lock()
		r.instance = &gameInstance{label: label, saveDirectory: directory}
		r.server.parkedMu.Unlock()
	}
	r.label = label
	r.platform = summary.Platform
	r.presented = 0
	// A new game's first vibration request is one this page has not seen, so
	// the counter starts where the core's does. A request the guest made
	// inside its own start reaches the page on the first pass of the loop,
	// which is what a title that buzzes on its splash screen expects.
	r.vibrationRequest = 0
	r.postMortem = ""
	if r.server.traceLimit > 0 {
		// The phase costs say which part of a round is expensive; only the
		// guest profile says which guest code is. A build that already pays
		// for the trace can afford a stack walk every thousand instructions.
		started.KTF().EnableProfile(0)
	}
	// The size reported is the one the platform took rather than the one the
	// page asked for: a platform may answer with a size of its own, and a page
	// that laid out for a screen the game is not drawing has the picture in
	// the wrong place.
	startedWidth, startedHeight := started.Screen()
	r.server.logger.Info("session started",
		"game", label, "platform", summary.Platform, "owner", summary.SaveOwner,
		"screen", fmt.Sprintf("%dx%d", startedWidth, startedHeight))
	r.reportEarlierLeftovers(directory, started.ArchiveIdentity(), label)
	r.started = startedMessage{
		Authentication: started.Authentication(),
		Game:           message.Game,
		ArchiveID:      fmt.Sprintf("%x", started.ArchiveIdentity()),
		Platform:       summary.Platform,
		AID:            summary.AID,
		PID:            summary.PID,
		Name:           summary.Name,
		SaveOwner:      summary.SaveOwner,
		MainClass:      summary.MainClass,
		Width:          startedWidth,
		Height:         startedHeight,
		AutoWidth:      summary.ScreenWidth,
		AutoHeight:     summary.ScreenHeight,
		Token:          r.token,
		CanWatch:       started.Cheat() != nil && started.Cheat().CanWatch(),
		CanTouch:       started.HasPointer(),
		CanCheckpoint:  started.CanCheckpoint() && directory != "",
		HasCheckpoint:  checkpointExists(directory, started.ArchiveIdentity()),
		Restored:       message.QuickLoad,
		Speed:          started.Speed(),
	}
	if message.QuickLoad {
		r.finishCheckpointLoad(message)
		return
	}
	identity := r.started
	r.send(serverMessage{Kind: serverStarted, ID: message.ID, Started: &identity})
	// A game that painted while starting has a picture already.
	r.presented = started.Flushes()
	r.forceFrame = true
	r.pushFrame()
	r.flushAudio()
}

// endGameContext releases the game's own lifetime. It runs where a game really
// ends and nowhere else — parking hands the context on with the game.
func (r *sessionRunner) endGameContext() {
	if r.gameCancel != nil {
		r.gameCancel()
		r.gameCancel = nil
	}
	r.gameCtx = nil
}

// park hands the running game to the server to hold under this runner's token,
// and forgets it here. The runner is about to end; the game is not.
func (r *sessionRunner) park() {
	r.clearTextInput()
	r.releaseHeldInput()
	game := r.game
	r.game = nil
	game.SetFrameUpdates(nil)
	// The game is told before it is handed over. A handset suspended an
	// application when a call arrived and called its pause entry point, and
	// this is the same moment: nobody is watching, the game stops being
	// ticked, and a title that wants to stop its own animation or note the
	// time is only able to because it was asked. A title with nothing to do
	// answers immediately, and a platform with no lifecycle answers nil.
	//
	// A failure here is not a reason to lose the game. The page may still come
	// back for it, and a title that failed its pause is one to report rather
	// than one to throw away — the resume that follows is what will find out
	// whether the game is still alive.
	if r.gameCtx != nil {
		if err := game.Pause(r.gameCtx); err != nil {
			r.server.logger.Warn("pausing the game before parking failed", "game", r.label, "error", err)
		}
	}
	if r.token == "" {
		// No token was ever issued, so no page could ask for this game back.
		game.Close()
		r.server.releaseSaveDirectory(r.saveDirectory)
		r.saveDirectory = ""
		r.endGameContext()
		return
	}
	// The game keeps its save directory while it waits, and a start that finds
	// the claim parked may take it; see saveclaim.go.
	r.server.parkSession(r.ownerKey(r.token), &parkedSession{
		game:          game,
		context:       r.gameCtx,
		cancel:        r.gameCancel,
		label:         r.label,
		platform:      r.platform,
		saveDirectory: r.saveDirectory,
		audio:         r.audio,
		started:       r.started,
		postMortem:    r.postMortem,
		presented:     r.presented,
	})
	// The context went with the game; this runner is not the one that ends it.
	r.gameCtx, r.gameCancel = nil, nil
	r.saveDirectory = ""
	r.token = ""
}

// resumeGame adopts a game the server has been holding. The page that asks
// already knows what it was playing, so the answer is the same `started` it
// got the first time, followed by the picture the game had when its page left.
func (r *sessionRunner) resumeGame(ctx context.Context, message clientMessage) {
	key := r.ownerKey(message.Token)
	if r.game != nil {
		if r.ownerKey(r.token) == key {
			r.started.Speed = r.game.Speed()
			identity := r.started
			r.send(serverMessage{Kind: serverStarted, ID: message.ID, Started: &identity})
			r.forceFrame = true
			r.pushFrame()
		} else {
			r.send(serverMessage{Kind: serverError, ID: message.ID, Message: "stop the current game before resuming another"})
		}
		return
	}
	if r.login.User.ID != "" {
		if !r.reserveAccountSlot(message.ID) {
			return
		}
		defer r.server.releaseAccountSlot(key)
	}
	if owner := r.server.attachedSession(key); owner != nil {
		if !message.Takeover && (owner.connectionCtx == nil || owner.connectionCtx.Err() == nil) {
			r.send(serverMessage{Kind: serverResumed, ID: message.ID, Occupied: true})
			return
		}
		if err := owner.askHandoff(ctx, key, nil); err != nil {
			r.send(serverMessage{Kind: serverError, ID: message.ID, Message: err.Error()})
			return
		}
	}
	parked, ok := r.server.resumeSession(key, r)
	if !ok {
		// An evicted or unknown token is not an error the page can act on
		// beyond forgetting it, and it is the ordinary case after a long
		// absence, so it answers rather than fails.
		r.send(serverMessage{Kind: serverResumed, ID: message.ID, Resumed: false,
			Occupied: r.server.attachedSession(key) != nil, Message: r.server.phrase("resume.none")})
		return
	}

	r.game = parked.game
	r.game.SetFrameUpdates(r.frames)
	r.game.SetOutputEpoch(r.outputEpoch.Load())
	r.saveDirectory = parked.saveDirectory
	r.gameCtx = parked.context
	r.gameCancel = parked.cancel
	r.label = parked.label
	r.platform = parked.platform
	r.audio = parked.audio
	if r.audio != nil {
		r.audio.mutex.Lock()
		r.audio.legacyReplay = !r.soundOwnership
		r.audio.pcmChannels = r.soundPCM
		r.audio.voiceSlots = r.soundVoice
		r.audio.mutex.Unlock()
	}
	r.started = parked.started
	r.postMortem = parked.postMortem
	r.presented = parked.presented
	// The vibration counter is adopted rather than reset. A parked game's last
	// request was made before this page existed — possibly minutes ago, since
	// what parks a game is its page going away — and starting from zero would
	// make the resumed page buzz once for a vibration that is long over. What
	// the player gets back is the game, not the request it made while nobody
	// was watching.
	if state, ok := parked.game.Vibration(); ok {
		r.vibrationRequest = state.Request
	} else {
		r.vibrationRequest = 0
	}
	r.token = message.Token
	if r.token == "" {
		r.token = parked.started.Token
	}
	r.started.Token = r.token

	// The other half of the pause above, and the half that matters most: the
	// clock moved while the game was parked, the same way it moves for a
	// handset that was suspended, and this is the call that lets a title
	// notice. It runs before the page is answered, so the picture that follows
	// is the one the resumed game has.
	if r.gameCtx != nil {
		if err := r.game.Resume(r.gameCtx); err != nil {
			r.server.logger.Warn("resuming the game failed", "game", r.label, "error", err)
		}
	}
	r.server.logger.Info("session resumed", "game", r.label)
	r.started.Speed = r.game.Speed()
	identity := r.started
	r.send(serverMessage{Kind: serverStarted, ID: message.ID, Started: &identity})
	// The game did not move while it was parked, so the picture it had is the
	// picture to show — the page has nothing on its canvas after reconnecting.
	r.forceFrame = true
	r.pushFrame()
	// The sound is rebuilt after the loop's next tick, not here. The guest
	// clock kept time while the game was parked, and until a tick advances
	// the audio timeline its presentation clock is the one from before the
	// park: a rebuild sent now anchors the page there, the first tick then
	// jumps by the whole park, the page refuses that batch as early and asks
	// for a second rebuild, and every voice is cut twice. The reset path
	// throws away that tick's catch-up events and replays at the new clock.
	r.audioNeedsReset = true
}

func (r *sessionRunner) stopGame() {
	r.closeGame()
	if r.audio != nil {
		// Whatever was sounding when the game ended has to be released, or the
		// page holds the last note forever.
		r.sendAudio([]audioEvent{{Kind: audioAllOff}}, false)
	}
}

// closeGame is everything a stop does to the game and nothing it says to the
// page. Closing the session is what writes out anything the title had not yet
// handed to the save store, and the claim on its saves is given back only
// after that. It waits on nothing but the game, which is what a stopping
// server needs of it: the message stopGame adds has to find room in a queue a
// page that has stopped reading no longer empties.
func (r *sessionRunner) closeGame() {
	r.clearTextInput()
	clear(r.heldKeys)
	r.heldPointer = nil
	if r.game != nil {
		r.game.Close()
	}
	r.game = nil
	r.forceFrame = false
	r.server.releaseSaveDirectory(r.saveDirectory)
	r.saveDirectory = ""
	r.endGameContext()
	r.server.releaseSession(r.ownerKey(r.token), r)
	// The token named this game; a page that reconnects after stopping one is
	// starting something new rather than resuming.
	r.token = ""
}

// stopRequested reports whether a stopping server has asked this runner to
// close its game.
func (r *sessionRunner) stopRequested() bool {
	select {
	case <-r.stop:
		return true
	default:
		return false
	}
}

// stopForServer closes the running game because the server is stopping. It is
// the close a page's own stop makes, made where that one is: in the loop,
// between rounds, on the goroutine that owns the session. Guest code is not
// re-entrant, so the goroutine that asked — the one draining the server —
// must not be the one that closes; a tick that was in flight when it asked has
// returned by the time this runs.
//
// The page is told nothing here. Its socket closes next, which it already
// reads as the server going away, and when the server is back its token names
// no game.
func (r *sessionRunner) stopForServer() {
	if r.game == nil {
		return
	}
	r.closeGame()
	r.server.logger.Info("session closed", "game", r.label, "reason", "server stopping")
}

// pushFrame hands the current picture to the encoder, or drops it when the
// previous one has not gone out yet. Dropping is the right answer: the game
// has already moved on, and sending a backlog of stale pictures to a phone
// that is behind makes it later still.
func (r *sessionRunner) pushFrame() {
	if r.game == nil {
		return
	}
	frame, ok := r.game.FrameUpdate()
	if !ok {
		return
	}
	// Scaling and duplicate detection belong to the encoder. A full queue
	// must not make the emulator magnify a picture that will be discarded.
	frame.Force = r.forceFrame
	frame.Epoch = r.outputEpoch.Load()
	select {
	case r.frames <- frame:
		r.forceFrame = false
	default:
		r.skipped++
	}
}

func (r *sessionRunner) flushAudio() {
	if r.audio == nil {
		return
	}
	events, overflow := r.audio.takeBatch()
	if overflow {
		r.server.logger.Debug("audio collector overflow; output recovery pending")
	}
	r.audioNeedsReset = r.audioNeedsReset || overflow
	if r.audioNeedsReset {
		// Wait for queue capacity before copying a whole output snapshot. Guest
		// execution continues; the next tick retries even without new events.
		if len(r.outText) == cap(r.outText) {
			if len(events) != 0 {
				r.shed.Add(1)
				r.shedTotal.Add(1)
			}
			return
		}
		if r.game != nil {
			events, overflow = r.audio.collectReplay(r.game.ResumeCheckpointOutput)
		}
		events = append([]audioEvent{{Kind: audioAllOff}}, events...)
		r.audioNeedsReset = !r.sendAudio(events, true) || overflow
		if !r.audioNeedsReset {
			r.server.logger.Debug("audio output reconstructed", "events", len(events))
		}
		return
	}
	if len(events) == 0 {
		return
	}
	if len(events) == 1 && events[0].Kind == audioClock &&
		(time.Since(r.audioSentAt) < clockOnlyInterval || len(r.outText) == cap(r.outText)) {
		return
	}
	r.sendAudio(events, true)
}

// clockOnlyInterval is how often a silent stretch tells the page that the
// clock has moved on. A timed page used to be told at every tick, so most of
// the sound messages it handled said only that. Skipping one loses nothing,
// because the next batch carries a later frontier, and a tick after a gap at
// least this long still sends at once, so a page whose server stalled moves
// its anchor on that frontier as before. Between the two, a page that has
// fallen behind learns it from its next batch, and audio.js moves the anchor
// for an event batch up to 200 ms late without asking for the output again.
//
// A full queue skips the frontier too. Queued and then shed, it would ask for
// a reconstruction, which cuts every sounding voice for a message that lost
// nothing.
const clockOnlyInterval = 100 * time.Millisecond

func (r *sessionRunner) reportStats() {
	elapsed := time.Since(r.statsSince)
	if elapsed < statsInterval {
		return
	}
	sent := r.sent.Swap(0)
	frameBytes := r.frameBytes.Swap(0)
	stats := statsMessage{
		Fps:            float64(sent) / elapsed.Seconds(),
		Skipped:        r.skipped,
		Shed:           r.shed.Swap(0),
		TickRate:       float64(r.ticks) / elapsed.Seconds(),
		BytesPerSecond: float64(r.written.Swap(0)) / elapsed.Seconds(),
	}
	if r.ticks > 0 {
		stats.TickMillis = float64(r.tickTotal.Microseconds()) / float64(r.ticks) / 1000
	}
	if sent > 0 {
		stats.FrameBytes = int(frameBytes / sent)
	}
	stats.Speed = r.guestSpeed(elapsed, true)
	r.sendDroppable(serverMessage{Kind: serverStats, Stats: &stats})
	r.skipped, r.ticks, r.tickTotal = 0, 0, 0
	r.statsSince = time.Now()
}

// guestSpeed is how much guest time the window bought, against how much real
// time it cost.
//
// This is the number the other statistics cannot produce between them. A
// session short of time drops no frames and reports no error: it hands the
// game less clock than the wall gave it and everything else stays plausible.
// Reading a tick cost against the frame rate only says so if you already know
// how many ticks the game takes per picture, which varies by title and by
// scene. This says it outright.
//
// **Below one is the reading worth acting on.** A session that keeps up sits
// at one, because the platforms pace a tick of guest time to a tick of real
// time and wait out the difference. Short of processor there is no difference
// left to wait out, and the shortfall lands here in proportion: three quarters
// means the game is playing a quarter slower than it was written to.
//
// Above one is not a session running fast. A guest clock advances by the
// larger of the tick it stands for and the work the guest actually did — a
// frame that takes a modelled handset longer than its own timer asked for took
// that long, and saying otherwise would be claiming a phone the game never ran
// on. Loading a world does it every time. It says the guest was busy, not that
// the server was quick, and nothing here is wrong when it happens.
//
// It answers zero when there is nothing to compare — no game, a platform
// without a clock of its own, or the first window after one started, whose
// guest clock began again at zero.
//
// mark moves the window's start to now, which the report that closes a window
// does and the one composed part way through a window must not: the mark and
// statsSince are a pair, and moving one without the other would measure guest
// time over the wrong stretch of wall time.
func (r *sessionRunner) guestSpeed(elapsed time.Duration, mark bool) float64 {
	guest, ok := time.Duration(0), false
	if r.game != nil {
		guest, ok = r.game.GuestElapsed()
	}
	if !ok {
		if mark {
			r.guestMarked = false
		}
		return 0
	}
	marked, since := r.guestMarked, r.guestSince
	if mark {
		r.guestSince, r.guestMarked = guest, true
	}
	if !marked || elapsed <= 0 || guest < since {
		return 0
	}
	return float64(guest-since) / float64(elapsed)
}

// runCheat drives the cheat engine on behalf of the panel. Every operation
// runs here, on the emulator's own goroutine, because reading and freezing
// guest memory is only safe between ticks.
func (r *sessionRunner) runCheat(message clientMessage) {
	if r.game == nil || r.game.Cheat() == nil {
		// The engine needs a flat guest address space to sweep, and saying so
		// beats a silent failure on a platform where the panel should not have
		// appeared.
		r.send(serverMessage{Kind: serverResult, ID: message.ID,
			Message: "this game has no searchable guest memory",
			Cheat:   &cheatResult{},
		})
		return
	}
	// Only a test server's text console asks for the console: making it binds
	// the image's key to the session, which a table the panel saves would
	// then carry, and the panel's operations never needed it.
	if r.server.textConsole && message.Op == "" {
		if console := r.game.CheatConsole(); console != nil {
			console.SetGame(r.label)
			text := console.Execute(message.Command)
			r.send(serverMessage{Kind: serverResult, ID: message.ID, Message: text, Cheat: &cheatResult{Searchable: true}})
			return
		}
	}

	result, err := runCheatOperation(r.game.Cheat(), r.label, message)
	if err != nil {
		r.send(serverMessage{Kind: serverError, ID: message.ID, Message: r.server.cheatRefusal(err)})
		return
	}
	result.Searchable = true
	r.send(serverMessage{Kind: serverResult, ID: message.ID, Cheat: result.normalize()})
}

// cheatRefusal is what the panel shows for a failed operation: the failures a
// player can act on in the panel's words, and anything else as it is.
func (s *Server) cheatRefusal(err error) string {
	switch {
	case errors.Is(err, cheat.ErrNoPreviousScan):
		return s.phrase("cheat.no-previous-scan")
	case errors.Is(err, cheat.ErrPanelTooManyCandidates):
		return s.phrase("cheat.too-many")
	case errors.Is(err, cheat.ErrNothingToUndo):
		return s.phrase("cheat.nothing-to-undo")
	}
	return err.Error()
}

// runCheatOperation is the panel's vocabulary. It is a switch over names
// rather than a method per message so that adding one is a case, and so that
// the shapes it answers stay the ones internal/cheat defines.
func runCheatOperation(engine *cheat.Session, game string, message clientMessage) (*cheatResult, error) {
	switch message.Op {
	case "scan":
		candidates, err := cheat.PanelScan(engine, message.Type, message.Filter, message.Operand)
		if err != nil {
			return nil, err
		}
		return &cheatResult{Count: candidates.Count, Items: candidates.Items}, nil
	case "refresh":
		candidates, err := cheat.PanelRefresh(engine)
		if err != nil {
			return nil, err
		}
		return &cheatResult{Count: candidates.Count, Items: candidates.Items}, nil
	case "undo":
		candidates, err := cheat.PanelUndo(engine)
		if err != nil {
			return nil, err
		}
		return &cheatResult{Count: candidates.Count, Items: candidates.Items}, nil
	case "reset":
		candidates, err := cheat.PanelReset(engine)
		if err != nil {
			return nil, err
		}
		return &cheatResult{Count: candidates.Count, Items: candidates.Items}, nil
	case "freeze":
		frozen, err := cheat.PanelFreezeValue(engine, message.Address, message.Operand, message.Type)
		if err != nil {
			return nil, err
		}
		return &cheatResult{Frozen: frozen}, nil
	case "unfreeze":
		frozen, err := cheat.PanelUnfreeze(engine, message.Address)
		if err != nil {
			return nil, err
		}
		return &cheatResult{Frozen: frozen}, nil
	case "frozen":
		return &cheatResult{Frozen: cheat.PanelFrozen(engine)}, nil
	case "watch":
		watches, err := cheat.PanelWatch(engine, message.Address)
		if err != nil {
			return nil, err
		}
		return &cheatResult{Watches: watches}, nil
	case "unwatch":
		watches, err := cheat.PanelUnwatch(engine, message.Address, message.All)
		if err != nil {
			return nil, err
		}
		return &cheatResult{Watches: watches}, nil
	case "hits":
		hits, err := cheat.PanelWatchHits(engine)
		if err != nil {
			return nil, err
		}
		return &cheatResult{Hits: &hits}, nil
	case "saveTable":
		table, err := cheat.PanelSaveTable(engine, game)
		if err != nil {
			return nil, err
		}
		return &cheatResult{Table: table}, nil
	case "loadTable":
		applied, _, err := cheat.PanelLoadTable(engine, message.Table)
		if err != nil {
			return nil, err
		}
		return &cheatResult{Applied: applied, Frozen: cheat.PanelFrozen(engine)}, nil
	}
	return nil, fmt.Errorf("unknown cheat operation %q", message.Op)
}

// storeReport writes the session's diagnostics where the debug-log API puts
// the browser's. The report is written by the side that has the numbers, which
// is now this one — a page that is only drawing pictures has nothing to say
// about why a game is slow.
//
// It writes into the directory the debug-log API does, so it answers to that
// route's rules: a release writes no report at all — its page has no button
// that asks — and a debug build writes no more than allowDebugReport allows.
// See debuglog.go.
func (r *sessionRunner) storeReport(message clientMessage) {
	if !r.server.diagnostics {
		r.send(serverMessage{Kind: serverError, ID: message.ID, Message: "this build does not collect run reports"})
		return
	}
	report := r.postMortem
	if r.game != nil {
		report = r.composeReport("")
	}
	if report == "" {
		r.send(serverMessage{Kind: serverResult, ID: message.ID, Message: "no game is running"})
		return
	}
	if !r.server.allowDebugReport(time.Now()) {
		r.server.logger.Warn("refused a session report over the rate", "game", r.label)
		r.send(serverMessage{Kind: serverError, ID: message.ID, Message: "too many reports; wait a minute and ask again"})
		return
	}
	label := message.Label
	if label == "" {
		label = r.label
	}
	path, err := r.writeReport(label, report)
	if err != nil {
		r.send(serverMessage{Kind: serverError, ID: message.ID, Message: err.Error()})
		return
	}
	r.send(serverMessage{Kind: serverResult, ID: message.ID, Message: path})
}

// endGame keeps a report of the running game and then closes it. cause says
// how it ended. store asks for the report to be written unasked, which is what
// an unexpected end deserves: a game that dies on its first tick never gives
// anyone the chance to ask, and it is the one whose numbers matter most.
func (r *sessionRunner) endGame(cause string, store bool) {
	if r.game == nil {
		return
	}
	r.postMortem = r.composeReport(cause)
	// A release build keeps the snapshot for a later request but has no trace
	// to put in a file, so it does not write one.
	if store && r.server.traceLimit > 0 {
		if _, err := r.writeReport(r.label, r.postMortem); err != nil {
			r.server.logger.Warn("post-mortem report could not be stored", "game", r.label, "error", err)
		}
	}
	r.stopGame()
}

// writeReport puts a report where the debug-log API serves them from.
func (r *sessionRunner) writeReport(label, report string) (string, error) {
	_, path, err := r.server.storeReport(label, []byte(report), time.Now())
	if err != nil {
		return "", err
	}
	r.server.logger.Info("stored a session report", "path", path, "bytes", len(report))
	return path, nil
}

// composeReport renders everything the session knows. cause is empty for a
// report the page asked for, and says how the session ended for one written
// because it did.
func (r *sessionRunner) composeReport(cause string) string {
	var report strings.Builder
	fmt.Fprintf(&report, "wfeature session report\ngenerated: %s\nprofile: %s\ngame: %s\n",
		time.Now().Format(time.RFC3339), backend.BuildProfile(), r.label)
	fmt.Fprintf(&report, "platform: %s\n", r.game.Platform())
	if cause != "" {
		fmt.Fprintf(&report, "ended: %s\n", cause)
	}
	fmt.Fprintf(&report, "frames sent: %d, dropped: %d (since the last stats report)\n",
		r.sent.Load(), r.skipped)
	if r.ticks > 0 {
		fmt.Fprintf(&report, "tick cost: entries=%d average=%s\n",
			r.ticks, (r.tickTotal / time.Duration(r.ticks)).Round(time.Microsecond))
		// The rate against the cost is what says whether the loop was working
		// or waiting: ticks a second times the average is the share of a core
		// the emulator actually used.
		if elapsed := time.Since(r.statsSince); elapsed > 0 {
			fmt.Fprintf(&report, "tick rate: %.1f/s, busy %.0f%% of a core\n",
				float64(r.ticks)/elapsed.Seconds(),
				100*float64(r.tickTotal)/float64(elapsed))
		}
	}
	if speed := r.guestSpeed(time.Since(r.statsSince), false); speed > 0 {
		fmt.Fprintf(&report, "guest speed: %.2fx real time\n", speed)
	}
	if shed := r.shedTotal.Load(); shed > 0 {
		fmt.Fprintf(&report, "messages shed to a slow connection: %d\n", shed)
	}
	// A callback that ended in an exception nothing caught no longer ends the
	// session, so a report that only carried `ended:` would show a title
	// failing every paint as a title that played. See docs/history/ktf.md,
	// "who catches what a callback threw".
	if uncaught, first := r.game.UncaughtCallbacks(); uncaught > 0 {
		fmt.Fprintf(&report, "callbacks ended by an uncaught exception: %d, first %s\n", uncaught, first)
	}
	if ktfSession := r.game.KTF(); ktfSession != nil {
		fmt.Fprintf(&report, "\n%s\n", ktfSession.HostCosts())
		if profile := ktfSession.Profile(); profile.Samples > 0 {
			fmt.Fprintf(&report, "\n===== guest profile =====\n%s\n", profile.Report(30))
		}
		diagnostics := ktfSession.Diagnostics()
		fmt.Fprintf(&report, "\nruntime events traced: %d\n", diagnostics.Traced)
		fmt.Fprintf(&report, "\n===== counted events =====\n%s\n", diagnostics.FormatCounts(0))
		if len(diagnostics.Trace) > 0 {
			fmt.Fprintf(&report, "\n===== recent boundary events =====\n")
			for _, event := range diagnostics.Trace {
				fmt.Fprintf(&report, "%d %s\n", event.Sequence, event.Event)
			}
		}
	}
	return report.String()
}

// writeMessages is the only goroutine that writes to the socket.
//
// It exists because a connection has one write mutex and everything here used
// to reach for it directly: pictures from the encoder, and audio and
// statistics from the emulator itself. The encoder blocking on a slow phone
// was the intended cost — a comment on writeFrames says as much — but the
// emulator blocking behind it was not, and that is what happened. A game in a
// busy scene sends a sound every tick, so every tick the emulator queued
// behind a frame going out over a phone link, and the wait landed on the
// guest's clock as slow motion. It never showed on a desktop, where a write to
// the loopback interface returns before the socket has done anything with it.
//
// Nothing on the emulator's path may wait for a socket. That is the whole rule
// this goroutine exists to keep.
//
// Everything already queued leaves in one write. A write is a packet, and
// behind a TLS proxy a record, and each carries headers a small message pays
// in full — a tick's sound is usually smaller than the headers that carry it.
func (r *sessionRunner) writeMessages(ctx context.Context, cancel context.CancelFunc) {
	// Cancelling on the way out ends the session rather than leaving a game
	// running for a page that can no longer be written to. The read side would
	// notice eventually; a dead socket does not deserve a core until it does.
	defer cancel()
	defer close(r.writerDone)
	var batch []outboundMessage
	var wire []wsproto.Message
	for {
		batch = batch[:0]
		var picture *outboundMessage
		select {
		case <-ctx.Done():
			return
		case message := <-r.outFrames:
			picture = &message
		case message := <-r.outText:
			batch = append(batch, message)
		}
		// The text queued ahead of a picture goes first. Start and resume
		// queue their answer before the forced picture, and a static game owes
		// no later picture to recover one the page ignored before it had the
		// answer. The count is a snapshot, so sound arriving meanwhile cannot
		// starve the picture.
		batch = r.drainText(batch)
		if picture == nil {
			select {
			case message := <-r.outFrames:
				picture = &message
			default:
			}
		}
		if picture == nil && holdsAudio(batch) {
			// A tick hands its picture to the encoder and its sound to this
			// queue together, and the sound arrives first. Waiting for the
			// picture puts both in one write; the wait is bounded, and skipped
			// when no picture is on its way.
			select {
			case <-r.frameSettled:
			default:
			}
			if r.encoding.Load() || len(r.frames) > 0 {
				timer := time.NewTimer(frameLinger)
				select {
				case message := <-r.outFrames:
					picture = &message
				case <-r.frameSettled:
					select {
					case message := <-r.outFrames:
						picture = &message
					default:
					}
				case <-timer.C:
				case <-ctx.Done():
					timer.Stop()
					return
				}
				timer.Stop()
				batch = r.drainText(batch)
			}
		}
		if picture != nil {
			batch = r.appendPicture(batch, *picture)
		}
		wire = wire[:0]
		written := 0
		epoch := r.outputEpoch.Load()
		for _, message := range batch {
			if message.timeline && message.epoch != epoch {
				continue
			}
			if message.binary != nil {
				wire = append(wire, wsproto.Message{Opcode: wsproto.OpBinary, Payload: message.binary})
				written += webSocketFrameSize(len(message.binary))
			} else {
				wire = append(wire, wsproto.Message{Opcode: wsproto.OpText, Payload: []byte(message.text)})
				written += webSocketFrameSize(len(message.text))
			}
		}
		if len(wire) == 0 {
			clear(batch)
			continue
		}
		_ = r.connection.SetWriteDeadline(time.Now().Add(writeTimeout))
		if err := r.connection.WriteBatch(wire); err != nil {
			if !errors.Is(err, wsproto.ErrClosed) {
				r.server.logger.Debug("session write failed", "error", err)
			}
			return
		}
		r.written.Add(uint64(written))
		if picture != nil && (!picture.timeline || picture.epoch == epoch) {
			r.frameBytes.Add(uint64(len(picture.binary)))
			r.sent.Add(1)
		}
		clear(batch)
	}
}

// frameLinger bounds how long sound waits for the picture of its own tick.
// Encoding one takes a millisecond or two; a picture later than this is
// skipped rather than waited for, and sound is not held longer than a frame's
// worth of time on any title here.
const frameLinger = 10 * time.Millisecond

// appendPicture orders the selected picture after its queued lifecycle messages.
// A reset may arrive after the writer's earlier text drain, followed by the
// picture that drain did not see yet. Once the picture is selected, its reset
// is already queued, so this final drain cannot let that picture overtake it.
func (r *sessionRunner) appendPicture(batch []outboundMessage, picture outboundMessage) []outboundMessage {
	return append(r.drainText(batch), picture)
}

// drainText moves what is queued now, and only that, onto batch.
func (r *sessionRunner) drainText(batch []outboundMessage) []outboundMessage {
	for pending := len(r.outText); pending > 0; pending-- {
		batch = append(batch, <-r.outText)
	}
	return batch
}

func holdsAudio(batch []outboundMessage) bool {
	for _, message := range batch {
		if message.audio {
			return true
		}
	}
	return false
}

// webSocketFrameSize is what a server frame carrying length bytes costs on the
// connection: the payload and its unmasked header.
func webSocketFrameSize(length int) int {
	switch {
	case length < 126:
		return length + 2
	case length <= 0xffff:
		return length + 4
	default:
		return length + 10
	}
}

// send queues a message for the page. It never blocks on the socket, and the
// callers that matter are on the emulator's goroutine.
//
// A message the session may not lose still waits for room in the queue, which
// is a backlog of sixty-odd messages deep and therefore a connection that has
// stopped rather than one that is behind. Everything sent from inside the tick
// loop while a game is playing — audio and statistics — is droppable, so that
// wait is not on the guest's path.
func (r *sessionRunner) send(message serverMessage) {
	r.queue(message, false)
}

// sendDroppable queues a message the session would rather lose than wait for.
// Audio and statistics both describe a moment that has already passed: a phone
// that is behind is better served by the next one than by all of them.
func (r *sessionRunner) sendDroppable(message serverMessage) {
	r.queue(message, true)
}

func (r *sessionRunner) queue(message serverMessage, droppable bool) bool {
	outgoing, ok := r.encodeText(message)
	return ok && r.enqueue(outgoing, droppable)
}

func (r *sessionRunner) encodeText(message serverMessage) (outboundMessage, bool) {
	message.Epoch = r.outputEpoch.Load()
	encoded, err := encodeMessage(message)
	if err != nil {
		r.server.logger.Warn("session message could not be encoded", "error", err)
		return outboundMessage{}, false
	}
	return outboundMessage{text: string(encoded), audio: message.Kind == serverAudio,
		epoch: message.Epoch, timeline: message.Kind == serverAudio || message.Kind == serverVibrate || message.Kind == serverStats}, true
}

// enqueue hands a finished message to the writer and reports whether it went.
func (r *sessionRunner) enqueue(outgoing outboundMessage, droppable bool) bool {
	if droppable {
		select {
		case r.outText <- outgoing:
			return true
		default:
			r.shed.Add(1)
			r.shedTotal.Add(1)
			return false
		}
	}
	select {
	case r.outText <- outgoing:
		return true
	case <-r.writerDone:
		// The page cannot be told anything more. Saying so once is the
		// writer's job and it has already done it.
		return false
	}
}

// sendAudio queues one batch of sound in the protocol the page asked for.
func (r *sessionRunner) sendAudio(events []audioEvent, droppable bool) bool {
	if !r.soundTiming {
		plain := events[:0]
		for _, event := range events {
			if event.Kind != audioClock {
				event.At = nil
				plain = append(plain, event)
			}
		}
		events = plain
	}
	if !r.soundResume {
		for i := range events {
			if events[i].Kind == audioNoteResume {
				events[i].Kind, events[i].Age = audioNoteOn, 0
			}
		}
	}
	if !r.soundWavePhase {
		for i := range events {
			events[i].FramePhase = 0
		}
	}
	if !r.soundVoice {
		events = withoutVoices(events)
	}
	if !r.soundWaveVelocity {
		for i := range events {
			if events[i].Kind == audioPlayWave {
				events[i].Velocity = 0
			}
		}
	}
	if !r.soundPCM {
		compatible := events[:0]
		for _, event := range events {
			if event.Kind == audioPCMControl {
				continue
			}
			event.PCMChannel = 0
			compatible = append(compatible, event)
		}
		events = compatible
	}
	if !r.soundOwnership {
		events = r.legacyAudio.flatten(events)
	}
	if len(events) == 0 {
		return true
	}
	if r.protocol != protocolStream {
		message := serverMessage{Kind: serverAudio, Audio: textAudio(events)}
		sent := r.queue(message, droppable)
		if !sent {
			r.audioNeedsReset = true
			r.server.logger.Debug("audio batch dropped; output recovery pending", "events", len(events))
		} else {
			r.audioSentAt = time.Now()
		}
		return sent
	}
	outgoing := outboundMessage{binary: r.audioDefinitions.encode(events), audio: true, epoch: r.outputEpoch.Load(), timeline: true}
	sent := r.enqueue(outgoing, droppable)
	if !sent {
		r.audioNeedsReset = true
		r.server.logger.Debug("audio batch dropped; output recovery pending", "events", len(events))
		// Whatever the lost message defined never reached the page.
		r.audioDefinitions.dropped()
	} else {
		r.audioSentAt = time.Now()
	}
	return sent
}

// readGameArchive resolves the archive path the picker offered and reads it.
// The page sends back the same string games.json gave it, percent-encoding and
// all, and it is resolved by the same gameFile the HTTP routes use: a session
// is not a way around either root.
func (s *Server) readGameArchive(gamePath string) ([]byte, string, error) {
	file, _, err := s.gameFileInQuery(gamePath)
	if err != nil {
		return nil, "", errors.New("game path is not inside a game directory")
	}
	reader, err := s.openArchive(file)
	if err != nil {
		return nil, "", fmt.Errorf("open the game archive: %w", err)
	}
	defer reader.Close()
	info, err := reader.Stat()
	if err != nil {
		return nil, "", fmt.Errorf("inspect the game archive: %w", err)
	}
	// All three platform loaders bound the input archive to 128 MiB. Apply
	// that bound before allocating bytes on behalf of a player.
	if !info.Mode().IsRegular() || info.Size() > 128<<20 {
		return nil, "", errors.New("game archive must be a regular file of at most 128 MiB")
	}
	archive := make([]byte, info.Size())
	_, err = io.ReadFull(reader, archive)
	if err != nil {
		return nil, "", fmt.Errorf("read the game archive: %w", err)
	}
	name := filepath.Base(file)
	return archive, strings.TrimSuffix(name, filepath.Ext(name)), nil
}

// saveDirectory is where one game's saves live: the same
// savedata/<profile>/<platform>/<owner> tree the native CLI and the save API
// use, so a session on the server and a session in the browser boot from one
// set of saves and nothing crosses the network. It is also this game's
// identity for the claim a session takes on it; see saveclaim.go. Empty for a
// game with no saves of its own.
func (paths savePaths) saveDirectory(platform, owner string) string {
	if owner == "" || ownerRejected(owner) {
		return ""
	}
	return filepath.Join(paths.platformSaveRoot(platform), owner)
}

// platformSaveRoot is the directory a platform's owner directories are in.
func (paths savePaths) platformSaveRoot(platform string) string {
	if platform != "" && platform != "ktf" && platforms[platform] {
		return filepath.Join(filepath.Dir(string(paths)), platform)
	}
	return string(paths)
}

// migrateSaveOwner moves saves an earlier build kept under an owner name this
// build no longer uses to the one saveDirectory now names, before anything
// claims the directory. A failure leaves the old saves where they were and is
// logged; the start goes on with the current owner.
func (s *Server) migrateSaveOwner(summary session.Summary, paths savePaths) {
	if err := session.MigrateSaveOwner(summary, paths.platformSaveRoot(summary.Platform)); err != nil {
		s.logger.Warn("saves kept under an earlier owner name were not moved", "platform", summary.Platform, "error", err)
	}
}

// saveStoreIn opens the store for a directory saveDirectory already named.
func (s *Server) saveStoreIn(directory string) backend.SaveStore {
	if directory == "" {
		return nil
	}
	return backend.NewDirectorySaveStore(directory)
}

// audioCollector is the session's audio sink. The guest plays sound by calling
// it, and the events are batched until the end of the tick and sent as one
// message: the page's synthesiser takes the same calls it always did, so
// moving emulation to the server changed nothing about how sound is made.
type audioCollector struct {
	mutex        sync.Mutex
	events       []audioEvent
	overflowed   bool
	replaying    bool
	legacyReplay bool
	pcmChannels  bool
	voiceSlots   bool
	at           *float64
}

// maxPendingAudio bounds what one tick may queue. A game that floods the sink
// while the connection is stalled must not grow this without limit.
const maxPendingAudio = 4096

func (a *audioCollector) append(event audioEvent) {
	a.mutex.Lock()
	defer a.mutex.Unlock()
	if event.Kind != audioAllOff {
		event.At = a.at
	}
	limit := maxPendingAudio
	if a.replaying {
		limit = maxReplayAudio
	}
	if len(a.events) >= limit {
		a.overflowed = true
		// The dropped batch may contain a note-off or clip cancellation. Clear
		// the device before retaining the new event, including an overflowing
		// stop, rather than letting old sources play indefinitely.
		clear(a.events)
		a.events = append(a.events[:0], audioEvent{Kind: audioAllOff})
	}
	a.events = append(a.events, event)
}

func (a *audioCollector) take() []audioEvent {
	events, _ := a.takeBatch()
	return events
}

func (a *audioCollector) PlayWave(channels uint8, samplingRate uint32, samples []int16) {
	a.AudioEvent(0, smaf.Event{Type: smaf.EventWave, WaveChannels: channels, SamplingRate: samplingRate, Wave: samples})
}

func (a *audioCollector) MIDINoteOn(channel, note, velocity uint8) {
	a.AudioEvent(0, smaf.Event{Type: smaf.EventNoteOn, Channel: channel, Note: note, Velocity: velocity})
}

func (a *audioCollector) MIDINoteOff(channel, note, velocity uint8) {
	a.AudioEvent(0, smaf.Event{Type: smaf.EventNoteOff, Channel: channel, Note: note, Velocity: velocity})
}

func (a *audioCollector) MIDIProgramChange(channel, program uint8) {
	a.AudioEvent(0, smaf.Event{Type: smaf.EventProgramChange, Channel: channel, Program: program})
}

func (a *audioCollector) MIDIControlChange(channel, control, value uint8) {
	a.AudioEvent(0, smaf.Event{Type: smaf.EventControlChange, Channel: channel, Control: control, Value: value})
}

func (a *audioCollector) MIDIPitchBend(channel uint8, value uint16) {
	a.AudioEvent(0, smaf.Event{Type: smaf.EventPitchBend, Channel: channel, Bend: value})
}

func (a *audioCollector) MIDISysEx(data []byte) {
	a.AudioEvent(0, smaf.Event{Type: smaf.EventSysEx, SysEx: data})
}

// AudioEvent preserves the clip that owns each output operation. PCM and SysEx
// storage is borrowed from the timeline and must be copied before queueing.
func (a *audioCollector) AudioEvent(sound backend.AudioHandle, event smaf.Event) {
	a.queueAudioEvent(sound, event, 0)
}

func (a *audioCollector) queueAudioEvent(sound backend.AudioHandle, event smaf.Event, framePhase uint32) {
	queued := audioEvent{Sound: uint32(sound), Channel: event.Channel, midiNote: event.MIDINote}
	switch event.Type {
	case smaf.EventWave:
		if len(event.Wave) == 0 {
			return
		}
		queued.Kind, queued.Channels, queued.Rate = audioPlayWave, event.WaveChannels, event.SamplingRate
		queued.PCMChannel, queued.Velocity = event.PCMChannel, event.Velocity
		queued.FramePhase = framePhase
		queued.pcm = make([]byte, len(event.Wave)*2)
		for index, sample := range event.Wave {
			binary.LittleEndian.PutUint16(queued.pcm[index*2:], uint16(sample))
		}
	case smaf.EventNoteOn:
		queued.Kind, queued.Note, queued.Velocity = audioNoteOn, event.Note, event.Velocity
		queued.Voice, queued.Pitch = event.Program, event.Value
	case smaf.EventVoice:
		if len(event.SysEx) == 0 || event.Program == 0 {
			return
		}
		queued.Kind, queued.Voice, queued.raw = audioVoice, event.Program, bytes.Clone(event.SysEx)
	case smaf.EventNoteOff:
		queued.Kind, queued.Note, queued.Velocity = audioNoteOff, event.Note, event.Velocity
	case smaf.EventProgramChange:
		queued.Kind, queued.Program = audioProgramChange, event.Program
	case smaf.EventControlChange:
		queued.Kind, queued.Control, queued.Value = audioControlChange, event.Control, uint16(event.Value)
	case smaf.EventPCMControl:
		queued.Kind, queued.PCMChannel, queued.Control, queued.Value = audioPCMControl, event.PCMChannel, event.Control, uint16(event.Value)
	case smaf.EventPitchBend:
		queued.Kind, queued.Value = audioPitchBend, event.Bend
	case smaf.EventSysEx:
		if len(event.SysEx) == 0 {
			return
		}
		// Preserve the raw setup for diagnostic and legacy sinks. A voice
		// stream already has the playable definitions, including ADPCM.
		if smaf.IsMobileVoiceSetup(event.SysEx) {
			a.mutex.Lock()
			skip := a.voiceSlots
			a.mutex.Unlock()
			if skip {
				return
			}
		}
		queued.Kind, queued.raw = audioSysEx, bytes.Clone(event.SysEx)
	default:
		return
	}
	a.append(queued)
}

func (a *audioCollector) StopSound(sound backend.AudioHandle) {
	a.append(audioEvent{Kind: audioStopSound, Sound: uint32(sound)})
}

func (a *audioCollector) SoundGain(sound backend.AudioHandle, gain uint16) {
	a.append(audioEvent{Kind: audioSoundGain, Sound: uint32(sound), Value: gain})
}

func (a *audioCollector) ResumeNote(sound backend.AudioHandle, channel, note, velocity uint8, age time.Duration) {
	a.append(audioEvent{Kind: audioNoteResume, Sound: uint32(sound), Channel: channel, Note: note, Velocity: velocity, Age: audioAgeMilliseconds(age)})
}

// audioAgeMilliseconds is a note's envelope age as the wire carries it.
func audioAgeMilliseconds(age time.Duration) uint32 {
	return uint32(min(max(age.Milliseconds(), 0), int64(1<<32-1)))
}

// Handoffs run between guest calls, never concurrently with a tick or input.
type sessionHandoff struct {
	key      string
	instance *gameInstance
	ctx      context.Context
	reply    chan struct{}
}

func (r *sessionRunner) askHandoff(ctx context.Context, key string, instance *gameInstance) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req := sessionHandoff{key: key, instance: instance, ctx: ctx, reply: make(chan struct{})}
	select {
	case r.handoffs <- req:
		select {
		case <-req.reply:
			return nil
		case <-r.done:
			return nil
		case <-ctx.Done():
		}
	case <-r.done:
		return nil
	case <-ctx.Done():
	}
	return errors.New("session handoff timed out; try again")
}

func (r *sessionRunner) handoff(request sessionHandoff) {
	defer close(request.reply)
	if request.ctx.Err() != nil || r.game == nil || r.ownerKey(r.token) != request.key || (request.instance != nil && r.instance != request.instance) {
		return
	}
	r.park()
	r.send(serverMessage{Kind: serverDetached})
}

// The socket may disappear before keyup. Release at the last guest coordinates
// while this runner still owns the game, before its pause callback runs.
func (r *sessionRunner) releaseHeldInput() (exited error) {
	for code := range r.heldKeys {
		if err := r.game.SendKey(r.gameCtx, session.KeyRelease, code); err != nil {
			if exited == nil && errors.Is(err, session.ErrExited) {
				exited = err
			}
			r.server.logger.Debug("releasing parked input failed", "error", err)
		}
	}
	clear(r.heldKeys)
	if point := r.heldPointer; point != nil {
		if err := r.game.SendPointer(r.gameCtx, "release", point.X, point.Y); err != nil {
			if exited == nil && errors.Is(err, session.ErrExited) {
				exited = err
			}
			r.server.logger.Debug("releasing parked touch failed", "error", err)
		}
		r.heldPointer = nil
	}
	return exited
}
