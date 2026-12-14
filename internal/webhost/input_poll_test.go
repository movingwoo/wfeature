package webhost

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"log/slog"
	"net"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/session"
	"github.com/movingwoo/wfeature/internal/testfixture"
	"github.com/movingwoo/wfeature/internal/wsproto"
)

func inputRunner(t *testing.T) *sessionRunner {
	t.Helper()
	archive, err := testfixture.SKTCletArchive(testfixture.SKTCletOptions{LongKey: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	store, _ := backend.NewMemorySaveStore(nil)
	game, err := session.Start(t.Context(), archive, session.Options{SaveStore: store})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(game.Close)
	return &sessionRunner{
		game: game, gameCtx: t.Context(), commandQueue: newCommandQueue(commandBuffer),
		server: &Server{logger: slog.New(slog.DiscardHandler)}, outText: make(chan outboundMessage, outboundBuffer),
	}
}

// A full queue used to swallow the final release and leave the earlier
// press held after every accepted command had finished.
func TestSocketKeepsReleaseAcrossFullCommandQueue(t *testing.T) {
	for _, deferred := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			r := inputRunner(t)
			ctx, cancel := context.WithCancel(t.Context())
			r.connectionCtx = ctx
			c, s := net.Pipe()
			client := wsproto.Client(c)
			r.connection = wsproto.Server(s)
			go r.readCommands(cancel)
			defer func() {
				cancel()
				c.Close()
				s.Close()
			}()
			write := func(m clientMessage) {
				t.Helper()
				body, err := json.Marshal(m)
				if err != nil {
					t.Fatal(err)
				}
				if err := client.WriteText(string(body)); err != nil {
					t.Fatal(err)
				}
			}
			press := clientMessage{Kind: clientKey, Action: session.KeyPress, Code: '1'}
			if !deferred {
				r.handle(ctx, press)
			}
			for range commandBuffer / 2 {
				write(clientMessage{Kind: clientKey, Action: session.KeyPress, Code: '3'})
				write(clientMessage{Kind: clientKey, Action: session.KeyRelease, Code: '3'})
			}
			synctest.Wait()
			if deferred {
				r.handle(ctx, press)
				if len(r.deferred) != commandBuffer {
					t.Fatal("the press did not stage the queued keys")
				}
			}
			write(clientMessage{Kind: clientKey, Action: session.KeyRelease, Code: '1'})
			synctest.Wait()
			r.drainCommands(ctx, 0)
			synctest.Wait()
			r.drainCommands(ctx, 0)
			if len(r.heldKeys) != 0 || len(r.game.HeldKeys()) != 0 {
				t.Fatalf("deferred=%t, lost release: host=%v guest=%v", deferred, r.heldKeys, r.game.HeldKeys())
			}
		})
	}
}

func lastNativeKey(t *testing.T, r *sessionRunner) uint32 {
	t.Helper()
	b, err := r.game.Cheat().ReadBytes(testfixture.SKTCletLastKey, 4)
	if err != nil {
		t.Fatal(err)
	}
	return binary.LittleEndian.Uint32(b)
}

func TestNativeInputServesControlsWithoutReenteringTheHandler(t *testing.T) {
	r := inputRunner(t)
	ctx := t.Context()
	r.enqueueCommand(t.Context(), clientMessage{Kind: clientKey, Action: session.KeyRelease, Code: '1'})
	r.enqueueCommand(t.Context(), clientMessage{Kind: clientKey, Action: session.KeyPress, Code: '2'})
	r.enqueueCommand(t.Context(), clientMessage{Kind: clientText, Action: "cancel", ID: 10})
	r.handle(ctx, clientMessage{Kind: clientKey, Action: session.KeyPress, Code: '1'})
	select {
	case m := <-r.outText:
		var got serverMessage
		if err := json.Unmarshal([]byte(m.text), &got); err != nil || got.Kind != serverResult || got.ID != 10 {
			t.Fatalf("control response: %s (%v)", m.text, err)
		}
	default:
		t.Fatal("control still waiting after the handler returned")
	}
	if lastNativeKey(t, r) != '1' || len(r.heldKeys) != 1 {
		t.Fatal("a later key entered the guest before the first press completed")
	}
	r.drainCommands(ctx, time.Second)
	if _, held := r.heldKeys['2']; !held || len(r.heldKeys) != 1 || lastNativeKey(t, r) != '2' {
		t.Fatal("deferred inputs were not delivered in order")
	}
}

func TestNativeInputSharesOneBoundedQueue(t *testing.T) {
	r := inputRunner(t)
	key := clientMessage{Kind: clientKey, Action: session.KeyRelease, Code: '1'}
	for range commandBuffer {
		if !r.enqueueCommand(t.Context(), key) {
			t.Fatal("refused a key with room in the queue")
		}
	}
	r.handle(t.Context(), clientMessage{Kind: clientKey, Action: session.KeyPress, Code: '1'})
	full, cancel := context.WithCancel(t.Context())
	cancel()
	if len(r.deferred) != commandBuffer || len(r.commands) != 0 || len(r.slots) != commandBuffer || r.enqueueCommand(full, key) {
		t.Fatal("moving queued keys to the foreground freed their slots")
	}
	r.drainCommands(t.Context(), 0)
	if len(r.heldKeys) != 0 || len(r.slots) != 0 || !r.enqueueCommand(t.Context(), key) {
		t.Fatal("dispatch did not return the input slots")
	}
}

// A cancelled reader left Ready true for every quantum of a long key
// callback. The game context stays live until the callback returns.
func TestNativeInputStopsEarlyYieldsOnShutdown(t *testing.T) {
	for _, end := range []string{"connected", "cancel", "stop"} {
		t.Run(end, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := inputRunner(t)
				r.stop = make(chan struct{})
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				r.enqueueCommand(ctx, clientMessage{Kind: clientKey, Action: session.KeyRelease, Code: '1'})
				input := r.inputContext(ctx).(*session.InputContext)
				poll := input.Yield
				turns := 0
				input.Yield = func() {
					turns++
					poll()
				}
				wantQueued := 1
				switch end {
				case "connected":
					wantQueued = 0
				case "cancel":
					cancel()
				case "stop":
					close(r.stop)
				}
				if err := r.game.SendKey(input, session.KeyPress, '1'); err != nil {
					t.Fatal(err)
				}
				if turns != 1 || input.Ready() || lastNativeKey(t, r) != '1' {
					t.Fatalf("turns=%d ready=%v key=%d", turns, input.Ready(), lastNativeKey(t, r))
				}
				if len(r.commands) != wantQueued || len(r.deferred) != 1-wantQueued || len(r.slots) != 1 {
					t.Fatalf("queued=%d deferred=%d slots=%d", len(r.commands), len(r.deferred), len(r.slots))
				}
			})
		})
	}
}

func TestFullQueuePreservesPointerOrderAndAllowsShutdown(t *testing.T) {
	for _, end := range []string{"drain", "cancel", "stop"} {
		t.Run(end, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				r := &sessionRunner{commandQueue: newCommandQueue(2), stop: make(chan struct{})}
				r.enqueueCommand(ctx, clientMessage{Kind: clientPointer, Action: session.PointerDrag, X: 12})
				r.enqueueCommand(ctx, clientMessage{Kind: clientQuickSave, ID: 7})
				result := make(chan bool, 1)
				go func() {
					result <- r.enqueueCommand(ctx, clientMessage{Kind: clientPointer, Action: session.PointerRelease, X: 13})
				}()
				synctest.Wait()
				if len(result) != 0 {
					t.Fatal("reader did not wait for room")
				}
				switch end {
				case "cancel":
					cancel()
				case "stop":
					close(r.stop)
				case "drain":
					if first := <-r.commands; first.Action != session.PointerDrag || first.X != 12 {
						t.Fatalf("first command = %+v", first)
					}
					<-r.slots
				}
				if accepted := <-result; accepted != (end == "drain") {
					t.Fatalf("accepted=%v on %s", accepted, end)
				}
				if end == "drain" {
					if save, release := <-r.commands, <-r.commands; save.ID != 7 || release.Action != session.PointerRelease || release.X != 13 {
						t.Fatalf("out of order: %+v, %+v", save, release)
					}
				}
			})
		})
	}
}

func TestNativeInputStopsLGTKeysAtTimelineChange(t *testing.T) {
	ctx := t.Context()
	archive, err := testfixture.LGTCheckpointArchive()
	if err != nil {
		t.Fatal(err)
	}
	game, err := session.Start(ctx, archive, session.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer game.Close()
	r := &sessionRunner{game: game, gameCtx: ctx, commandQueue: newCommandQueue(commandBuffer)}
	r.enqueueCommand(t.Context(), clientMessage{Kind: clientKey, Action: session.KeyPress, Code: '1'})
	r.enqueueCommand(t.Context(), clientMessage{Kind: clientQuickLoad})
	r.enqueueCommand(t.Context(), clientMessage{Kind: clientKey, Action: session.KeyPress, Code: '2'})
	if _, err := game.Tick(r.inputContext(ctx), tickBudget); err != nil {
		t.Fatal(err)
	}
	b, err := game.Cheat().ReadBytes(testfixture.LGTCheckpointLastKey, 4)
	if err != nil || binary.LittleEndian.Uint32(b) != '1' || !slices.Equal(game.HeldKeys(), []int32{'1'}) {
		t.Fatalf("key=%x err=%v holds=%v", b, err, game.HeldKeys())
	}
	if len(r.deferred) != 1 || r.deferred[0].Kind != clientQuickLoad || len(r.commands) != 1 || len(r.slots) != 2 {
		t.Fatal("a later input passed a pending quick load")
	}
}

func TestNativeInputTakesCheckpointInOrder(t *testing.T) {
	r := inputRunner(t)
	ctx := t.Context()
	r.started.CanCheckpoint = true
	r.saveDirectory = t.TempDir()
	r.enqueueCommand(t.Context(), clientMessage{Kind: clientKey, Action: session.KeyRelease, Code: '1'})
	r.enqueueCommand(t.Context(), clientMessage{Kind: clientKey, Action: session.KeyPress, Code: '2'})
	r.enqueueCommand(t.Context(), clientMessage{Kind: clientQuickSave, ID: 10})
	r.enqueueCommand(t.Context(), clientMessage{Kind: clientKey, Action: session.KeyPress, Code: '3'})
	r.enqueueCommand(t.Context(), clientMessage{Kind: clientText, Action: "cancel", ID: 11})
	r.handle(ctx, clientMessage{Kind: clientKey, Action: session.KeyPress, Code: '1'})
	if len(r.outText) != 0 || r.started.HasCheckpoint {
		t.Fatal("a checkpoint or later control ran inside a key press")
	}
	r.drainCommands(ctx, 0)
	if len(r.outText) != 2 || lastNativeKey(t, r) != '3' {
		t.Fatal("expected both replies and the final key")
	}
	for _, id := range []uint64{10, 11} {
		var got serverMessage
		m := <-r.outText
		if err := json.Unmarshal([]byte(m.text), &got); err != nil || got.Kind != serverResult || got.ID != id {
			t.Fatalf("want result %d, got %s (%v)", id, m.text, err)
		}
	}
	saved, err := loadCheckpointSlot(r.saveDirectory, r.game.ArchiveIdentity())
	if err != nil {
		t.Fatal(err)
	}
	archive, err := testfixture.SKTCletArchive(testfixture.SKTCletOptions{LongKey: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.game.LoadCheckpoint(ctx, archive, saved); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.game.HeldKeys(), []int32{'2'}) || lastNativeKey(t, r) != '2' {
		t.Fatal("checkpoint did not capture the second press alone")
	}
}

func TestNativeControlWaitsForOutputAndChecksIdentity(t *testing.T) {
	r := inputRunner(t)
	ctx := t.Context()
	r.soundTiming = true
	r.textInput, r.textInputID = &backend.TextInput{}, 8
	r.outputEpoch.Store(2)
	cancel := clientMessage{Kind: clientText, Action: "cancel", ID: 13, Edit: 8, Epoch: 2}
	press := clientMessage{Kind: clientKey, Action: session.KeyPress, Code: '1', Epoch: 2}
	r.outText = make(chan outboundMessage, 1)
	r.outText <- outboundMessage{}
	r.enqueueCommand(t.Context(), cancel)
	r.enqueueCommand(t.Context(), clientMessage{Kind: clientAudioResume, Epoch: 2})
	r.handle(ctx, press)
	if r.textInput == nil || r.audioNeedsReset || len(r.deferred) != 1 {
		t.Fatal("an edit or later control passed a blocked reply")
	}
	<-r.outText
	r.drainCommands(ctx, 0)
	if r.textInput != nil || !r.audioNeedsReset || len(r.outText) != 1 {
		t.Fatal("deferred controls were lost")
	}
	<-r.outText
	r.textInput, r.textInputID = &backend.TextInput{}, 9
	r.enqueueCommand(t.Context(), cancel)
	r.handle(ctx, press)
	if r.textInput == nil || len(r.outText) != 1 {
		t.Fatal("an old editor cancelled a new one")
	}
	<-r.outText
	r.outputEpoch.Add(1)
	press.Epoch++
	cancel.Edit = 9
	r.enqueueCommand(t.Context(), cancel)
	r.handle(ctx, press)
	if len(r.outText) != 0 {
		t.Fatal("an old timeline received a success reply")
	}
	r.drainCommands(ctx, 0)
	if r.textInput == nil || len(r.outText) != 1 {
		t.Fatal("an old timeline changed the current edit")
	}
	var reply serverMessage
	if err := json.Unmarshal([]byte((<-r.outText).text), &reply); err != nil || reply.Kind != serverError {
		t.Fatalf("stale reply = %+v (%v)", reply, err)
	}
}
