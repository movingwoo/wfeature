package session

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/jvm"
	"github.com/movingwoo/wfeature/internal/platform/ktf"
	"github.com/movingwoo/wfeature/internal/platform/lgt"
	"github.com/movingwoo/wfeature/internal/platform/skt"
	"github.com/movingwoo/wfeature/internal/platform/skt/clet"
	"github.com/movingwoo/wfeature/internal/testfixture"
)

// sktFixture is the MIDlet that paints into whatever surface it is handed. It
// is read from the platform package's testdata rather than copied: one fixture
// with one behaviour is worth more than two that can drift apart.
//
// It is the Canvas MIDlet in the shape a handset was sent — the JAR beside the
// .msd naming it — because that is how an SKT title actually arrives, and the
// bare JAR on its own is claimed by no vendor now.
func sktFixture(t *testing.T) []byte {
	t.Helper()
	archive, err := os.ReadFile(filepath.Join("..", "platform", "skt", "testdata", "canvas-skt.zip"))
	if err != nil {
		t.Fatalf("read the SKT fixture: %v", err)
	}
	return archive
}

func TestInspectNamesTheGameAndItsSaveOwner(t *testing.T) {
	summary, err := Inspect(sktFixture(t))
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if summary.Platform != "skt" {
		t.Errorf("platform = %q, want skt", summary.Platform)
	}
	if summary.Name == "" || summary.MainClass == "" {
		t.Errorf("summary = %+v, want a name and a main class", summary)
	}
	// The owner names the save directory, so it has to be answered for every
	// platform or the Host cannot find a game's progress.
	if summary.SaveOwner == "" {
		t.Error("no save owner")
	}
}

func TestInspectRefusesSomethingThatIsNoArchive(t *testing.T) {
	if _, err := Inspect([]byte("not an archive")); err == nil {
		t.Fatal("nonsense bytes were accepted")
	}
}

// A package whose payload was locked before it was distributed is refused by
// name, the way a zip of zips is. Both are files a Host should say a sentence
// about rather than pass a loader's complaint along: neither is damaged, and
// what a person does next differs for each.
func TestInspectNamesALockedPackageForWhatItIs(t *testing.T) {
	_, err := Inspect(lockedPackage(t))
	if err == nil {
		t.Fatal("a locked package was accepted")
	}
	if !errors.Is(err, ErrDRMWrapped) {
		t.Fatalf("Inspect = %v, want it to answer %v", err, ErrDRMWrapped)
	}
	// The two other refusals are the ones this must not be mistaken for: they
	// send a person looking for a different file or a fix that does not exist.
	if errors.Is(err, ErrUnsupportedArchive) || errors.Is(err, ErrArchiveOfArchives) {
		t.Errorf("a locked package answered another refusal as well: %v", err)
	}
	// The loader's own sentence names the entry that is locked, which is what
	// makes the error worth reading in a log.
	if !strings.Contains(err.Error(), lockedPayloadName) {
		t.Errorf("Inspect = %q, want it to name the locked entry", err)
	}
}

// The name of the entry a lockedPackage locks, which is the payload name a
// descriptor points at.
const lockedPayloadName = "AI0000.jar"

// lockedPackage builds what one of these actually is: an ordinary archive,
// with an ordinary descriptor, whose payload entry is a locked container
// instead of the JAR the descriptor names. There is no encrypted content in
// this repository and none is needed — what is read is the header on the
// front, and the rest is filler.
func lockedPackage(t *testing.T) []byte {
	t.Helper()
	container := []byte{'o', 'd', 'c', 'f', 0, 2, 0, 0}
	box := make([]byte, 16)
	// A 32-bit size of one says the real size is the 64-bit field that follows
	// the type.
	binary.BigEndian.PutUint32(box, 1)
	copy(box[4:], "odrm")
	binary.BigEndian.PutUint64(box[8:], uint64(16+(8<<10)))
	container = append(container, box...)
	container = append(container, make([]byte, 8<<10)...)

	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for name, body := range map[string][]byte{
		"__adf__":         []byte("aid:AI0000\n"),
		lockedPayloadName: container,
	} {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatalf("build the archive: %v", err)
		}
		if _, err := entry.Write(body); err != nil {
			t.Fatalf("build the archive: %v", err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("build the archive: %v", err)
	}
	return buffer.Bytes()
}

func TestStartTickAndFrameSpeakOnePlatformNeutralShape(t *testing.T) {
	// A MIDlet has no flush counter of its own — it draws into the surface the
	// Host gave it — so this is the platform where the shared "did the picture
	// change?" answer is actually manufactured.
	running, err := Start(context.Background(), sktFixture(t), Options{})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer running.Close()

	if running.Platform() != "skt" {
		t.Errorf("platform = %q", running.Platform())
	}
	if !running.Running() {
		t.Fatal("the session is not running after a successful start")
	}
	// The fixture paints once as it comes up, so there is a frame before the
	// first tick.
	if running.Flushes() == 0 {
		t.Fatal("nothing was flushed by the start")
	}
	frame, width, height, ok := running.Frame()
	if !ok {
		t.Fatal("no frame after the start")
	}
	if width != DefaultWidth || height != DefaultHeight {
		t.Fatalf("frame is %dx%d, want %dx%d", width, height, DefaultWidth, DefaultHeight)
	}
	if len(frame) != width*height*4 {
		t.Fatalf("frame is %d bytes, want %d", len(frame), width*height*4)
	}

	progress, err := running.Tick(context.Background(), 8*time.Millisecond)
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if progress.Exited {
		t.Fatal("the session exited on its first tick")
	}
	// A MIDlet has no clock of its own, so the tick has to ask to be paced. A
	// Host that believed "no wait" would spin a core and run the game as fast
	// as the machine allows.
	if progress.Wait != FramePace {
		t.Fatalf("wait = %v, want one frame", progress.Wait)
	}
	if err := running.SendKey(context.Background(), KeyPress, 148); err != nil {
		t.Fatalf("SendKey: %v", err)
	}
	if _, err := running.Tick(context.Background(), 8*time.Millisecond); err != nil {
		t.Fatalf("Tick after a key: %v", err)
	}
	// The key reached the game, which repaints on it.
	if running.Flushes() < 2 {
		t.Errorf("flushes = %d after a key, want the repaint to have counted", running.Flushes())
	}
}

func TestPreparedArchiveUsesInspectedOwnerThroughStartAndRestore(t *testing.T) {
	archive := sktFixture(t)
	prepared, err := PrepareArchive(archive)
	if err != nil {
		t.Fatal(err)
	}
	want, err := Inspect(archive)
	if err != nil {
		t.Fatal(err)
	}
	metadata := prepared.Summary()
	if metadata != want {
		t.Fatalf("prepared summary %+v, want %+v", metadata, want)
	}
	metadata.SaveOwner = "different"
	options := Options{SaveStore: backend.NewDirectorySaveStore(t.TempDir())}
	game, err := prepared.Start(t.Context(), options)
	if err != nil {
		t.Fatal(err)
	}
	defer game.Close()
	if game.Summary() != want || game.archiveIdentity != backend.SaveIdentity(archive) {
		t.Fatalf("started with different archive metadata: %+v", game.Summary())
	}
	checkpoint, err := game.CaptureCheckpoint(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := prepared.ValidateCheckpoint(t.Context(), checkpoint, options); err != nil {
		t.Fatal(err)
	}
	restored, err := prepared.RestoreCheckpoint(t.Context(), checkpoint, options)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if restored.Summary() != want || restored.archiveIdentity != game.archiveIdentity {
		t.Fatal("restored with different archive metadata")
	}
}

func TestKeyActionsAreAClosedSet(t *testing.T) {
	for _, action := range []string{KeyPress, KeyRelease} {
		if _, ok := ktfKeyEventType(action); !ok {
			t.Errorf("the Host vocabulary %q is not translated", action)
		}
	}
	// A Host's repeat is not translated on any platform now: it is the
	// operating system's cadence rather than a handset's, and SendKey drops it
	// before a platform is asked. The repeat a title does get is made by the
	// session's own clock.
	if _, ok := ktfKeyEventType(KeyRepeat); ok {
		t.Error("a Host repeat was translated for the WIPI Java platform")
	}
	if _, ok := ktfKeyEventType("wiggle"); ok {
		t.Fatal("an unknown key action was translated")
	}
}

// A held keyboard key is repeated by the operating system, and what the page
// used to forward was that cadence — thirty a second, set by the user rather
// than by any handset. The platforms whose event kinds are a press and a
// release have nothing to deliver for one either way, and delivering a press
// would hand the title a second press with no release between, which is what
// made two Clet titles dash again on every repeat.
func TestARepeatIsNotASecondPressWhereNothingRepeats(t *testing.T) {
	for _, test := range []struct {
		action  string
		pressed bool
		deliver bool
	}{
		{KeyPress, true, true},
		{KeyRelease, false, true},
	} {
		pressed, deliver, ok := lgtKeyEvent(test.action)
		if !ok {
			t.Errorf("the Host vocabulary %q is not translated", test.action)
			continue
		}
		if deliver != test.deliver || (deliver && pressed != test.pressed) {
			t.Errorf("%q became pressed=%v deliver=%v, want pressed=%v deliver=%v",
				test.action, pressed, deliver, test.pressed, test.deliver)
		}
	}
	if _, _, ok := lgtKeyEvent(KeyRepeat); ok {
		t.Error("a Host repeat was translated for the Clet platform")
	}
	if _, _, ok := lgtKeyEvent("wiggle"); ok {
		t.Fatal("an unknown key action was translated")
	}
}

// The repeat a title does get is the handset's, made here rather than
// forwarded: nothing for the first 600ms of a hold, then one every 250ms. The
// fixture repaints on every key event it is given, so the flush counter is
// what says whether one arrived.
func TestAHeldKeyRepeatsOnTheHandsetsClock(t *testing.T) {
	running, err := Start(context.Background(), sktFixture(t), Options{})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer running.Close()

	at := time.Now()
	running.now = func() time.Time { return at }

	tick := func(advance time.Duration) uint64 {
		t.Helper()
		at = at.Add(advance)
		progress, err := running.Tick(context.Background(), 8*time.Millisecond)
		if err != nil {
			t.Fatalf("Tick: %v", err)
		}
		if progress.Exited {
			t.Fatal("the fixture exited")
		}
		return running.Flushes()
	}

	// The first tick anchors the clock, and the press is a press like any
	// other: what follows is the only thing under test.
	tick(0)
	if err := running.SendKey(context.Background(), KeyPress, 148); err != nil {
		t.Fatalf("SendKey: %v", err)
	}
	flushes := tick(0)

	if painted := tick(599 * time.Millisecond); painted != flushes {
		t.Fatalf("the key repeated %v into the hold", 599*time.Millisecond)
	}
	if painted := tick(time.Millisecond); painted == flushes {
		t.Fatal("no repeat once the handset's delay was up")
	}
	flushes = running.Flushes()
	if painted := tick(249 * time.Millisecond); painted != flushes {
		t.Fatal("a second repeat inside the handset's interval")
	}
	if painted := tick(time.Millisecond); painted == flushes {
		t.Fatal("no repeat an interval after the first")
	}

	// Letting go stops it, and a Host's own repeat — which older pages still
	// send — is not a substitute: it goes nowhere.
	if err := running.SendKey(context.Background(), KeyRelease, 148); err != nil {
		t.Fatalf("SendKey: %v", err)
	}
	flushes = tick(0)
	if painted := tick(time.Second); painted != flushes {
		t.Fatal("a key that was let go of went on repeating")
	}
	if err := running.SendKey(context.Background(), KeyRepeat, 148); err != nil {
		t.Fatalf("SendKey: %v", err)
	}
	if painted := tick(0); painted != flushes {
		t.Fatal("a Host repeat reached the game")
	}
}

// A repeat is the handset repeating, so it runs at the speed the handset is
// running at: everything else a multiplier touches is scaled the same way.
func TestTheRepeatClockTakesTheSpeedTheHostSet(t *testing.T) {
	running, err := Start(context.Background(), sktFixture(t), Options{})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer running.Close()

	at := time.Now()
	running.now = func() time.Time { return at }
	running.SetSpeed(4)

	tick := func(advance time.Duration) uint64 {
		t.Helper()
		at = at.Add(advance)
		if _, err := running.Tick(context.Background(), 8*time.Millisecond); err != nil {
			t.Fatalf("Tick: %v", err)
		}
		return running.Flushes()
	}

	tick(0)
	if err := running.SendKey(context.Background(), KeyPress, 148); err != nil {
		t.Fatalf("SendKey: %v", err)
	}
	flushes := tick(0)
	// A quarter of the handset's delay in wall time, which is the whole of it
	// in a guest running four times as fast.
	if painted := tick(149 * time.Millisecond); painted != flushes {
		t.Fatal("the key repeated before the delay, even scaled")
	}
	if painted := tick(time.Millisecond); painted == flushes {
		t.Fatal("no repeat once the scaled delay was up")
	}
}

func TestKeyCodesTranslateOnlyWhereTheyMust(t *testing.T) {
	// The browser sends MIDP-style codes. A WIPI game compares against
	// different numbers for the direction pad and the soft keys, while digits
	// pass through untouched — translating those would break the keypad.
	for _, test := range []struct {
		from int32
		to   int32
		what string
	}{
		{141, ktf.KeyUp, "up"}, {146, ktf.KeyDown, "down"},
		{142, ktf.KeyLeft, "left"}, {145, ktf.KeyRight, "right"},
		{148, ktf.KeyFire, "fire"},
		// The three soft keys, including the third one a handset carries
		// beside the two under the screen — one title's submenu is on it and
		// the choice that leaves the screen is on the third. These positive
		// numbers are what the page sent when it carried all three under
		// their own names. It does not any more, and they stay translated
		// because a shell served from a phone's cache is a page from an
		// older build still sending them.
		{6, ktf.KeyLeftSoft, "left soft"},
		{7, ktf.KeyRightSoft, "right soft"},
		{9, ktf.KeyThirdSoft, "third soft"},
	} {
		if got := ktfKeyCode(test.from); got != test.to {
			t.Errorf("code %d became %d, want %d (%s)", test.from, got, test.to, test.what)
		}
	}
	for _, code := range []int32{'0', '9', '*', '#', 48, 57} {
		if got := ktfKeyCode(code); got != code {
			t.Errorf("code %d became %d; digits and symbols pass through", code, got)
		}
	}
	// The send key is the one the keypad has no other way to reach, and the one
	// a title tends to answer with a quick save. It has to arrive as the WIPI
	// code a game compares against rather than as the page's own number.
	if got := ktfKeyCode(10); got != ktf.KeyCall {
		t.Errorf("the send key became %d, want %d", got, ktf.KeyCall)
	}
	// The keypad's Menu button is the handset's left soft key, and it is the
	// one key here that needs no translating at all: `MH_KEY_SOFT1` and the
	// MIDP soft key a MIDlet of this era compares against are both -6. That is
	// what lets one number on the page serve every platform — the WIPI paths
	// take what this returns, and the MIDP one takes the page's code
	// untouched — so it is pinned on both sides. Sending the page's older
	// positive 6 instead would arrive at a MIDlet as a code no title has.
	if got := ktfKeyCode(midpKeyMenu); got != ktf.KeyLeftSoft {
		t.Errorf("the menu key became %d, want %d", got, ktf.KeyLeftSoft)
	}
	if midpKeyMenu != skt.KeyCodeSoft1 {
		t.Errorf("the page's menu key is %d, but a MIDlet's soft key is %d", midpKeyMenu, skt.KeyCodeSoft1)
	}
	// The right soft key is the same arrangement one number along:
	// `MH_KEY_SOFT2` and the MIDP right soft key are both -7, so the page's
	// 우상단 button reaches every platform untranslated too.
	if got := ktfKeyCode(midpKeySoft2); got != ktf.KeyRightSoft {
		t.Errorf("the right soft key became %d, want %d", got, ktf.KeyRightSoft)
	}
	if midpKeySoft2 != skt.KeyCodeSoft2 {
		t.Errorf("the page's right soft key is %d, but a MIDlet's is %d", midpKeySoft2, skt.KeyCodeSoft2)
	}
}

// midpKeyMenu and midpKeySoft2 are the codes `web/app.js` sends for the
// keypad's 메뉴 and 우상단 buttons. `web/keypad.test.mjs` holds the page's end
// of this.
const (
	midpKeyMenu  int32 = -6
	midpKeySoft2 int32 = -7
)

func TestClosingTwiceIsSafe(t *testing.T) {
	// A game that exits closes the session from inside Tick, and the Host
	// closes it again on its way out.
	running, err := Start(context.Background(), sktFixture(t), Options{})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	running.Close()
	running.Close()
	if running.Running() {
		t.Fatal("a closed session still reports itself running")
	}
	if _, err := running.Tick(context.Background(), time.Millisecond); err == nil {
		t.Fatal("a closed session ticked")
	}
	if err := running.SendKey(context.Background(), KeyPress, 148); err == nil {
		t.Fatal("a closed session took a key")
	}
	if _, _, _, ok := running.Frame(); ok {
		t.Fatal("a closed session answered with a frame")
	}
}

func TestScaleIsIgnoredWhereTheRuntimeOwnsItsSurface(t *testing.T) {
	// The MIDP runtimes enforce the dimensions they were given, so magnifying
	// their surface would make them reject every frame. The filter belongs to
	// the platforms that hand over a finished picture.
	running, err := Start(context.Background(), sktFixture(t), Options{Scale: 3})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer running.Close()
	_, width, height, ok := running.Frame()
	if !ok {
		t.Fatal("no frame")
	}
	if width != DefaultWidth || height != DefaultHeight {
		t.Fatalf("frame is %dx%d, want the unmagnified %dx%d", width, height, DefaultWidth, DefaultHeight)
	}
}

func TestScreenSizeIsTheHostsToChoose(t *testing.T) {
	running, err := Start(context.Background(), sktFixture(t), Options{Width: 128, Height: 160})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer running.Close()
	_, width, height, ok := running.Frame()
	if !ok {
		t.Fatal("no frame")
	}
	if width != 128 || height != 160 {
		t.Fatalf("frame is %dx%d, want 128x160", width, height)
	}
}

// A game ends when the player picks the option that quits, and the call that
// was running guest code at the time is the one that finds out. That used to
// reach a page as "the game failed", printed over the last frame of a game
// that had finished normally — and the session stayed up, streaming that frame
// for as long as the page was open.
func TestAGuestEndingIsAnEndingRatherThanAFailure(t *testing.T) {
	for _, ending := range []error{ktf.ErrGuestExited, lgt.ErrGuestExited, clet.ErrGuestExited} {
		running := &Session{}
		wrapped := fmt.Errorf("notify KTF card key: %w", ending)
		if err := running.endedOrFailed(wrapped); !errors.Is(err, ErrExited) {
			t.Fatalf("a guest ending answered %v, want ErrExited", err)
		}
		if running.Running() {
			t.Fatal("the session is still running after its game ended")
		}
		// **The ending keeps its text.** The Host reads this after the game is
		// gone, and it is the only thing that separates a title's own quit
		// menu from one that gave up on its first screen.
		if reason := running.ExitReason(); !strings.Contains(reason, wrapped.Error()) {
			t.Fatalf("the ending was recorded as %q, want %q", reason, wrapped.Error())
		}
	}

	running := &Session{}
	failure := errors.New("the core faulted")
	if err := running.endedOrFailed(failure); !errors.Is(err, failure) {
		t.Fatalf("a real failure answered %v, want it kept", err)
	}
	if reason := running.ExitReason(); reason != "" {
		t.Fatalf("a failure was recorded as an ending: %q", reason)
	}
	if err := running.endedOrFailed(nil); err != nil {
		t.Fatalf("a call that succeeded answered %v", err)
	}
}

// The cheat engine is reached through the session rather than through KTF(),
// because reaching through KTF() is what kept the engine LGT already had from
// ever answering a browser. The MIDP runtime has no guest address space at all
// and used to answer nil here; it now lays a synthetic one over its object
// graph, so every platform this emulator runs answers an engine.
func TestCheatIsAnsweredWhereThereIsGuestMemoryToSearch(t *testing.T) {
	running, err := Start(context.Background(), sktFixture(t), Options{})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer running.Close()
	engine := running.Cheat()
	if engine == nil {
		t.Fatal("a MIDP runtime answered no cheat engine")
	}
	if running.CheatConsole() == nil {
		t.Error("a MIDP runtime answered no cheat console")
	}
	// The regions are the graph: a MIDlet that has started has at least its own
	// class's statics in one, and an engine with nothing to sweep would answer
	// an empty list without failing.
	if len(engine.Regions()) == 0 {
		t.Error("the MIDP engine found nothing to search")
	}
	// A watch names the code behind a write. There are no instructions to trap
	// here, so the interpreter reports its own stores instead — see
	// internal/platform/skt/watch.go — and a Host reads this as "offer the
	// watch control".
	if !engine.CanWatch() {
		t.Error("the MIDP engine says it cannot watch writes")
	}

	// A session that never started answers the same way rather than panicking
	// on the way to finding out which platform it is.
	var missing *Session
	if missing.Cheat() != nil || missing.CheatConsole() != nil {
		t.Error("a nil session answered a cheat engine")
	}
	empty := &Session{}
	if empty.Cheat() != nil || empty.CheatConsole() != nil {
		t.Error("a session with no platform answered a cheat engine")
	}
}

// The MIDP surface is the one a MIDlet's own threads paint into, and those
// threads are goroutines: a paint can land while the Host is still reading the
// last picture. So the surface answers with a copy, and the picture a Host was
// given stays the picture it was given.
func TestCaptureFramebufferAnswersACopy(t *testing.T) {
	surface, err := newCaptureFramebuffer(2, 1)
	if err != nil {
		t.Fatal(err)
	}
	red := []byte{0xff, 0, 0, 0xff, 0xff, 0, 0, 0xff}
	if err := surface.Present(backend.Frame{Width: 2, Height: 1, RGBA: red}); err != nil {
		t.Fatal(err)
	}

	first, width, height := surface.Frame()
	if width != 2 || height != 1 {
		t.Fatalf("frame is %dx%d, want 2x1", width, height)
	}

	blue := []byte{0, 0, 0xff, 0xff, 0, 0, 0xff, 0xff}
	if err := surface.Present(backend.Frame{Width: 2, Height: 1, RGBA: blue}); err != nil {
		t.Fatal(err)
	}
	second, _, _ := surface.Frame()

	if first[0] != 0xff || first[2] != 0 {
		t.Fatalf("presenting again rewrote the frame already handed out: %v", first)
	}
	if second[0] != 0 || second[2] != 0xff {
		t.Fatalf("the second frame is %v, want the blue one", second)
	}
	if &first[0] == &second[0] {
		t.Fatal("two frames share one array")
	}
}

// TestSpeedIsOneSettingAcrossEveryPlatform covers the arithmetic a Host uses
// to turn a multiplier into the wait it takes between callbacks. Every
// platform here means the same thing by the number, so the conversion is the
// same one everywhere and lives in one place.
func TestSpeedIsOneSettingAcrossEveryPlatform(t *testing.T) {
	for _, testCase := range []struct {
		speed float64
		want  time.Duration
	}{
		{1, FramePace},
		{2, FramePace / 2},
		{0.5, FramePace * 2},
		// A speed nothing set is the speed the game was written for.
		{0, FramePace},
	} {
		if got := guestPace(FramePace, testCase.speed); got != testCase.want {
			t.Errorf("at %vx a %v pace is %v, want %v", testCase.speed, FramePace, got, testCase.want)
		}
	}
}

// Parking a game is the Host telling it that nobody is watching, and resuming
// is telling it they are back. Every platform has to answer the pair, because
// the Host that drives them does not know which platform it has — and two of
// the three had the callbacks implemented and unreachable until this layer
// existed to call them.
func TestParkingAndResumingReachEveryPlatform(t *testing.T) {
	ctx := context.Background()
	running, err := Start(ctx, sktFixture(t), Options{})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer running.Close()

	if running.Paused() {
		t.Fatal("a game nobody parked reports itself paused")
	}
	if err := running.Pause(ctx); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	if !running.Paused() {
		t.Fatal("a parked game does not report itself paused")
	}
	// A socket can drop while a park is already under way, so the pair has to
	// be safe to call twice. The second call is the one that would reach a
	// platform whose lifecycle refuses a pause it is already in.
	if err := running.Pause(ctx); err != nil {
		t.Fatalf("Pause twice: %v", err)
	}
	// A parked game does not run. Ticking one would be the Host contradicting
	// what it just told the guest, and it is what makes a forgotten resume
	// visible instead of silent.
	if _, err := running.Tick(ctx, 8*time.Millisecond); !errors.Is(err, ErrPaused) {
		t.Fatalf("Tick on a parked game = %v, want ErrPaused", err)
	}
	if err := running.Resume(ctx); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if running.Paused() {
		t.Fatal("a resumed game still reports itself paused")
	}
	if err := running.Resume(ctx); err != nil {
		t.Fatalf("Resume twice: %v", err)
	}
	// A game that was parked and came back is a game that still ticks. The
	// whole point of parking is that the session survives it.
	if _, err := running.Tick(ctx, 8*time.Millisecond); err != nil {
		t.Fatalf("Tick after a park and a resume: %v", err)
	}
}

// A Host may call either half on a session whose game has already gone — a
// socket closing and a guest exiting race each other — and the answer is the
// one every other call here gives rather than a panic.
func TestParkingASessionWithNoGameSaysThereIsNone(t *testing.T) {
	ctx := context.Background()
	running, err := Start(ctx, sktFixture(t), Options{})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	running.Close()
	if err := running.Pause(ctx); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("Pause on a closed session = %v, want ErrNotRunning", err)
	}
	if err := running.Resume(ctx); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("Resume on a closed session = %v, want ErrNotRunning", err)
	}
}

// The same ending, one moment earlier: a guest that quits inside `startApp`
// before the start has returned. There is no session to hang the reason on,
// so the reason travels in the error and a Host matches ErrExited on it —
// which is what lets a page say "the game closed itself" where it used to
// print the platform's own text as a fault.
func TestAGuestThatEndedDuringItsStartIsAnEnding(t *testing.T) {
	for _, ending := range []error{ktf.ErrGuestExited, lgt.ErrGuestExited, clet.ErrGuestExited} {
		wrapped := fmt.Errorf("start KTF main class Clet: %w", ending)
		err := startEndedOrFailed(wrapped)
		if !errors.Is(err, ErrExited) {
			t.Fatalf("a guest ending during start answered %v, want ErrExited", err)
		}
		// The platform's own chain is what says which call the guest was
		// inside and where it left from, so it has to survive the wrapping.
		if !errors.Is(err, ending) || !strings.Contains(err.Error(), wrapped.Error()) {
			t.Fatalf("the ending was reported as %q, want the platform's chain", err)
		}
	}

	// Everything else stays a failure. A start that could not read the archive
	// is not a game that finished, and reporting it as one would hide it.
	failure := errors.New("open KTF archive: not a zip")
	if err := startEndedOrFailed(failure); errors.Is(err, ErrExited) || !errors.Is(err, failure) {
		t.Fatalf("a failed start answered %v, want the failure", err)
	}
	if err := startEndedOrFailed(nil); err != nil {
		t.Fatalf("a start that worked answered %v", err)
	}
}

// Closing an LGT session whose destroyClet never returns ends in closeWait:
// the call is cut off there and the close returns. The call used to run under
// a context that never ended, so such a title held a stopping server, and an
// app reopened behind it, for ever.
func TestClosingAnLGTSessionWhoseDestroyNeverReturnsEnds(t *testing.T) {
	wait := closeWait
	closeWait = 200 * time.Millisecond
	t.Cleanup(func() { closeWait = wait })
	archive, err := testfixture.LGTEndlessDestroyArchive()
	if err != nil {
		t.Fatal(err)
	}
	store, _ := backend.NewMemorySaveStore([]backend.SaveEntry{{Key: "fs/progress", Data: []byte("saved")}})
	s, err := Start(t.Context(), archive, Options{SaveStore: store})
	if err != nil {
		t.Fatal(err)
	}
	lgtCheckpointTicks(t, s, 2)
	closed := make(chan struct{})
	go func() {
		s.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("closing the session still waits on a destroyClet that never returns")
	}
	if data, found, err := backend.ReadSave(store, "fs/progress"); err != nil || !found || string(data) != "saved" {
		t.Fatalf("after the close the save holds %q (found=%t, err=%v)", data, found, err)
	}
}

// A title whose menu quits on a held key ends inside the handset repeat a
// tick delivers before it runs the guest. That ending carries its reason the
// same as one from anywhere else: a Host reports exits from ExitReason, and
// an ending with nothing attached reads as a crash.
func TestAnEndingInsideAKeyRepeatKeepsItsReason(t *testing.T) {
	running, clock := startSpeedChangeFixture(t, 1)
	vm := running.KTF().Client.JVM()
	const card = "test/QuitOnRepeat"
	for name, descriptor := range map[string]string{
		"showNotify": "(Z)V",
		"paint":      "(Lorg/kwis/msp/lcdui/Graphics;)V",
	} {
		if err := vm.RegisterNative(card, name, descriptor, func(*jvm.VM, []jvm.Value) (jvm.Value, error) {
			return jvm.VoidValue(), nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := vm.RegisterNative(card, "keyNotify", "(II)Z", func(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
		if eventType, _ := arguments[1].Int32(); eventType == ktf.KeyRepeated {
			return jvm.VoidValue(), fmt.Errorf("Jlet.notifyDestroyed: %w", ktf.ErrGuestExited)
		}
		return jvm.IntValue(0), nil
	}); err != nil {
		t.Fatal(err)
	}
	display := &jvm.Object{ClassName: "org/kwis/msp/lcdui/Display", Fields: map[string]jvm.Value{}}
	quitting := &jvm.Object{ClassName: card, Fields: map[string]jvm.Value{}}
	if _, err := vm.InvokeVirtual(display, "pushCard", "(Lorg/kwis/msp/lcdui/Card;)V", jvm.ReferenceValue(quitting)); err != nil {
		t.Fatalf("push the quitting card: %v", err)
	}

	if _, err := running.Tick(t.Context(), 8*time.Millisecond); err != nil {
		t.Fatalf("anchoring tick: %v", err)
	}
	if err := running.SendKey(t.Context(), KeyPress, '5'); err != nil {
		t.Fatalf("press: %v", err)
	}
	clock.Advance(600 * time.Millisecond)
	progress, err := running.Tick(t.Context(), 8*time.Millisecond)
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if !progress.Exited {
		t.Fatalf("progress = %+v, want the repeat to have ended the game", progress)
	}
	if !strings.Contains(progress.ExitReason, "Jlet.notifyDestroyed") {
		t.Fatalf("ExitReason = %q, want the platform's own text", progress.ExitReason)
	}
	if progress.ExitReason != running.ExitReason() {
		t.Fatalf("ExitReason = %q, session recorded %q", progress.ExitReason, running.ExitReason())
	}
}
