package webhost

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/cheat"
	"github.com/movingwoo/wfeature/internal/platform/ktf"
	"github.com/movingwoo/wfeature/internal/session"
	"github.com/movingwoo/wfeature/internal/testfixture"
	"github.com/movingwoo/wfeature/internal/wipic"
	"github.com/movingwoo/wfeature/internal/wsproto"
)

// sessionFixture stands up a server whose game root holds the MIDlet that
// paints, and opens a session on it. The whole point of this file is that the
// path a phone uses can be driven end to end from Go: a real handshake, a real
// game, real frames, and no browser anywhere.
func sessionFixture(t *testing.T, query ...string) (*wsproto.Conn, string) {
	t.Helper()
	archive, err := os.ReadFile(filepath.Join("..", "platform", "skt", "testdata", "canvas-skt.zip"))
	if err != nil {
		t.Fatalf("read the canvas fixture: %v", err)
	}
	root := t.TempDir()
	gameRoot := filepath.Join(root, "games")
	if err := os.MkdirAll(filepath.Join(gameRoot, "skt"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(gameRoot, "skt", "canvas.zip"), archive, 0o644); err != nil {
		t.Fatalf("write the fixture: %v", err)
	}
	logRoot := filepath.Join(root, "logs")
	server := newTestServer(t, Options{
		GameRoot: gameRoot,
		SaveRoot: filepath.Join(root, "savedata", "ktf"),
		LogRoot:  logRoot,
	})
	httpServer := httptest.NewServer(server)
	t.Cleanup(httpServer.Close)

	connection, _, err := wsproto.Dial("ws://"+strings.TrimPrefix(httpServer.URL, "http://")+"/api/session?"+strings.Join(query, "&"), nil)
	if err != nil {
		t.Fatalf("dial the session: %v", err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	return connection, logRoot
}

// expectMessage reads until a text message of the wanted kind arrives, letting
// frames, audio and stats pass. A session says several things at once, and a
// test that insisted on their order would be testing the scheduler.
func expectMessage(t *testing.T, connection *wsproto.Conn, kind string) serverMessage {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		opcode, payload, err := connection.ReadMessage()
		if err != nil {
			t.Fatalf("waiting for %q: %v", kind, err)
		}
		if opcode != wsproto.OpText {
			continue
		}
		var message serverMessage
		if err := json.Unmarshal(payload, &message); err != nil {
			t.Fatalf("decode %q: %v", payload, err)
		}
		if message.Kind == serverError && kind != serverError {
			t.Fatalf("session reported an error while waiting for %q: %s", kind, message.Message)
		}
		if message.Kind == kind {
			return message
		}
	}
	t.Fatalf("no %q message arrived", kind)
	return serverMessage{}
}

// expectFrame reads until a picture arrives and decodes it, which is the only
// way to know the page would have had something to draw.
func expectFrame(t *testing.T, connection *wsproto.Conn) (width, height int) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		opcode, payload, err := connection.ReadMessage()
		if err != nil {
			t.Fatalf("waiting for a frame: %v", err)
		}
		if opcode != wsproto.OpBinary {
			// An error on the way to a picture is what the picture was
			// supposed to prove did not happen, so it fails here rather than
			// being skipped over on the way to the next frame.
			var message serverMessage
			if json.Unmarshal(payload, &message) == nil && message.Kind == serverError {
				t.Fatalf("session reported an error while waiting for a frame: %s", message.Message)
			}
			continue
		}
		image, err := png.Decode(bytes.NewReader(payload))
		if err != nil {
			t.Fatalf("the frame is not a PNG: %v", err)
		}
		bounds := image.Bounds()
		return bounds.Dx(), bounds.Dy()
	}
	t.Fatal("no frame arrived")
	return 0, 0
}

func send(t *testing.T, connection *wsproto.Conn, message clientMessage) {
	t.Helper()
	encoded, err := json.Marshal(message)
	if err != nil {
		t.Fatalf("encode %+v: %v", message, err)
	}
	if err := connection.WriteText(string(encoded)); err != nil {
		t.Fatalf("send %s: %v", message.Kind, err)
	}
}

// The page decides from this one field whether to show the run log and the
// report button, so a ready message without it is a release-looking debug run.
func TestSessionReadySaysWhichBuildAnswered(t *testing.T) {
	connection, _ := sessionFixture(t)
	ready := expectMessage(t, connection, serverReady)
	if ready.Profile != backend.BuildProfile() {
		t.Errorf("ready profile = %q, want %q", ready.Profile, backend.BuildProfile())
	}
}

func TestSessionAuthenticationReportsUnsupportedAndRetainsItOnResume(t *testing.T) {
	connection, _ := sessionFixture(t)
	expectMessage(t, connection, serverReady)
	send(t, connection, clientMessage{Kind: clientStart, Game: "games/skt/canvas.zip"})
	started := expectMessage(t, connection, serverStarted)
	if started.Started == nil || started.Started.Authentication != backend.AuthenticationUnsupported {
		t.Fatalf("authentication result = %+v", started.Started)
	}
	expectFrame(t, connection)
	send(t, connection, clientMessage{Kind: clientPark})
	expectMessage(t, connection, serverResult)
	send(t, connection, clientMessage{Kind: clientResume, Token: started.Started.Token})
	resumed := expectMessage(t, connection, serverStarted)
	if resumed.Started == nil || resumed.Started.Authentication != backend.AuthenticationUnsupported {
		t.Fatalf("resumed authentication = %+v", resumed)
	}
}

func TestSessionAuthenticationAppliesLicenseAndRetainsItOnResume(t *testing.T) {
	t.Run("implicit handset", func(t *testing.T) {
		testSessionLicenseStatus(t, backend.AuthenticationSKTLicense)
	})
	t.Run("configured handset", func(t *testing.T) {
		if err := wipic.SetSubscriberNumber("01023456789"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(wipic.ResetSubscriberNumber)
		testSessionLicenseStatus(t, backend.AuthenticationGuestManaged)
	})
}

func testSessionLicenseStatus(t *testing.T, want backend.AuthenticationStatus) {
	t.Helper()
	connection, logs := sessionFixture(t)
	archive, err := os.ReadFile(filepath.Join("..", "platform", "skt", "testdata", "license.jar"))
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := os.ReadFile(filepath.Join("..", "platform", "skt", "testdata", "LICENSE.MF"))
	if err != nil {
		t.Fatal(err)
	}
	var container bytes.Buffer
	writer := zip.NewWriter(&container)
	for name, data := range map[string][]byte{"fixture.msd": descriptor, "fixture.jar": archive} {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(logs), "games", "skt", "license.zip"), container.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	expectMessage(t, connection, serverReady)
	send(t, connection, clientMessage{Kind: clientStart, Game: "games/skt/license.zip"})
	started := expectMessage(t, connection, serverStarted)
	if started.Started == nil || started.Started.Authentication != want {
		t.Fatalf("authentication result = %+v", started.Started)
	}
	send(t, connection, clientMessage{Kind: clientPark})
	expectMessage(t, connection, serverResult)
	send(t, connection, clientMessage{Kind: clientResume, Token: started.Started.Token})
	resumed := expectMessage(t, connection, serverStarted)
	if resumed.Started == nil || resumed.Started.Authentication != want {
		t.Fatalf("resumed authentication = %+v", resumed)
	}
	// An older page may still send its saved false preference. Compatibility
	// belongs to the server default now, so that obsolete field has no effect.
	send(t, connection, clientMessage{Kind: clientStop})
	if err := connection.WriteText(`{"kind":"start","game":"games/skt/license.zip","authentication":false}`); err != nil {
		t.Fatal(err)
	}
	again := expectMessage(t, connection, serverStarted)
	if again.Started == nil || again.Started.Authentication != want {
		t.Fatalf("obsolete preference changed automatic policy: %+v", again.Started)
	}

}

func TestSessionRunsAGameAndSendsPictures(t *testing.T) {
	connection, _ := sessionFixture(t)
	expectMessage(t, connection, serverReady)

	send(t, connection, clientMessage{Kind: clientStart, Game: "games/skt/canvas.zip"})
	started := expectMessage(t, connection, serverStarted)
	if started.Started == nil {
		t.Fatal("the started message carries no description")
	}
	if started.Started.Platform != "skt" {
		t.Errorf("platform = %q, want skt", started.Started.Platform)
	}
	if started.Started.Authentication != backend.AuthenticationUnsupported {
		t.Fatalf("default authentication = %q", started.Started.Authentication)
	}
	// The page lays out from these before the first picture arrives.
	if started.Started.Width != 240 || started.Started.Height != 320 {
		t.Errorf("screen = %dx%d, want 240x320", started.Started.Width, started.Started.Height)
	}
	// The save owner is what the server roots this game's saves under. Without
	// it a session would silently play with no persistence.
	if started.Started.SaveOwner == "" {
		t.Error("no save owner")
	}

	width, height := expectFrame(t, connection)
	if width != 240 || height != 320 {
		t.Fatalf("frame is %dx%d, want 240x320", width, height)
	}

	// Input reaches the game: the fixture repaints on a key, so another
	// picture arriving is the proof.
	send(t, connection, clientMessage{Kind: clientKey, Action: "press", Code: 148})
	expectFrame(t, connection)

	// The keypad's Menu button is the handset's left soft key, and it is the
	// one key the page sends as a negative number. What is checked here is the
	// protocol rather than the reaction: a MIDlet's soft key runs a command
	// instead of reaching the Canvas, and this fixture has no commands, so a
	// picture is not owed. The session has to take it and carry on, which the
	// next key's picture says and which an error message would now fail.
	send(t, connection, clientMessage{Kind: clientKey, Action: "press", Code: -6})
	send(t, connection, clientMessage{Kind: clientKey, Action: "release", Code: -6})
	send(t, connection, clientMessage{Kind: clientKey, Action: "press", Code: 148})
	expectFrame(t, connection)
}

// A handful of titles were packaged for a smaller phone and load their artwork
// by the screen they are given, so the page may ask for one. What the started
// message then has to carry is the screen the platform took, because that is
// what the picture will be.
func TestSessionRunsAGameOnTheScreenThePageAsksFor(t *testing.T) {
	connection, _ := sessionFixture(t)
	expectMessage(t, connection, serverReady)

	send(t, connection, clientMessage{Kind: clientStart, Game: "games/skt/canvas.zip", Width: 176, Height: 220})
	started := expectMessage(t, connection, serverStarted)
	if started.Started == nil {
		t.Fatal("the started message carries no description")
	}
	if started.Started.Width != 176 || started.Started.Height != 220 {
		t.Errorf("screen = %dx%d, want 176x220", started.Started.Width, started.Started.Height)
	}
	width, height := expectFrame(t, connection)
	if width != 176 || height != 220 {
		t.Fatalf("frame is %dx%d, want the screen that was asked for", width, height)
	}
}

// A size no handset ever had is refused rather than clamped: it can only come
// from a page this server does not serve, and starting a game on a screen
// nothing was drawn for is worse than not starting it.
func TestSessionRefusesAScreenOutsideTheHandsetRange(t *testing.T) {
	connection, _ := sessionFixture(t)
	expectMessage(t, connection, serverReady)

	send(t, connection, clientMessage{Kind: clientStart, Game: "games/skt/canvas.zip", Width: 20000, Height: 220})
	refusal := expectMessage(t, connection, serverError)
	if !strings.Contains(refusal.Message, "screen") {
		t.Errorf("refusal = %q, want it to name the screen", refusal.Message)
	}
}

func TestSessionMagnifiesWhenTheScaleIsRaised(t *testing.T) {
	// The filter runs on the server, so a phone receives pixels it can draw
	// without resampling — and this is a WIPI-only path, so on a MIDlet the
	// scale must change nothing rather than break the picture.
	connection, _ := sessionFixture(t)
	expectMessage(t, connection, serverReady)
	send(t, connection, clientMessage{Kind: clientStart, Game: "games/skt/canvas.zip"})
	expectMessage(t, connection, serverStarted)
	expectFrame(t, connection)

	send(t, connection, clientMessage{Kind: clientScale, Value: 2})
	width, height := expectFrame(t, connection)
	if width != 240 || height != 320 {
		t.Fatalf("a magnified MIDlet frame is %dx%d, want the surface it drew into", width, height)
	}
}

// A zip of zips is a bag of games rather than a game, and the page says so in
// the language the rest of its refusals are in — the person holding the file is
// the one who has to unpack it.
func TestSessionNamesABagOfGamesForWhatItIs(t *testing.T) {
	root := t.TempDir()
	gameRoot := filepath.Join(root, "games", "skt")
	if err := os.MkdirAll(gameRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for _, name := range []string{"ep1.zip", "ep2.zip"} {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte("PK\x05\x06")); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gameRoot, "bag.zip"), buffer.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	server := newTestServer(t, Options{
		GameRoot: filepath.Join(root, "games"),
		SaveRoot: filepath.Join(root, "savedata", "ktf"),
		LogRoot:  filepath.Join(root, "logs"),
	})
	httpServer := httptest.NewServer(server)
	t.Cleanup(httpServer.Close)
	connection, _, err := wsproto.Dial("ws://"+strings.TrimPrefix(httpServer.URL, "http://")+"/api/session", nil)
	if err != nil {
		t.Fatalf("dial the session: %v", err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	expectMessage(t, connection, serverReady)

	send(t, connection, clientMessage{Kind: clientStart, Game: "games/skt/bag.zip"})
	refusal := expectMessage(t, connection, serverError)
	if !strings.Contains(refusal.Message, "zip") {
		t.Errorf("refusal = %q, want it to name what the file is", refusal.Message)
	}
}

// A package that was locked before it was distributed is the other refusal a
// person can act on, and it is said in the same language for the same reason.
// What it must not say is that the file is damaged or of a format this does
// not read: the file is whole, and those two sentences send someone looking
// for a fix that is not the one they need.
func TestSessionNamesALockedPackageForWhatItIs(t *testing.T) {
	root := t.TempDir()
	gameRoot := filepath.Join(root, "games", "skt")
	if err := os.MkdirAll(gameRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	// The payload entry the descriptor names is a locked container rather than
	// the JAR it should be. The contents are filler: what is read is the
	// header on the front of it.
	container := []byte{'o', 'd', 'c', 'f', 0, 2, 0, 0}
	box := make([]byte, 16)
	binary.BigEndian.PutUint32(box, 1)
	copy(box[4:], "odrm")
	binary.BigEndian.PutUint64(box[8:], uint64(16+(8<<10)))
	container = append(container, box...)
	container = append(container, make([]byte, 8<<10)...)

	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for name, body := range map[string][]byte{
		"__adf__":    []byte("aid:AI0000\n"),
		"AI0000.jar": container,
	} {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gameRoot, "locked.zip"), buffer.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	server := newTestServer(t, Options{
		GameRoot: filepath.Join(root, "games"),
		SaveRoot: filepath.Join(root, "savedata", "ktf"),
		LogRoot:  filepath.Join(root, "logs"),
	})
	httpServer := httptest.NewServer(server)
	t.Cleanup(httpServer.Close)
	connection, _, err := wsproto.Dial("ws://"+strings.TrimPrefix(httpServer.URL, "http://")+"/api/session", nil)
	if err != nil {
		t.Fatalf("dial the session: %v", err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	expectMessage(t, connection, serverReady)

	send(t, connection, clientMessage{Kind: clientStart, Game: "games/skt/locked.zip"})
	refusal := expectMessage(t, connection, serverError)
	if !saysSentence(t, "start.locked", refusal.Message) {
		t.Errorf("refusal = %q, want it to say the file is locked", refusal.Message)
	}
	// The loader's own English complaint reaching a page is the failure this
	// replaced: it is written for a log, not for the person holding the file.
	if strings.Contains(refusal.Message, "read archive") {
		t.Errorf("refusal = %q, want the page's sentence rather than the loader's", refusal.Message)
	}
}

func TestSessionRefusesAGamePathOutsideTheGameRoot(t *testing.T) {
	connection, _ := sessionFixture(t)
	expectMessage(t, connection, serverReady)
	for _, path := range []string{"games/../../etc/passwd", "games/%2e%2e/escape.jar", "/etc/passwd"} {
		send(t, connection, clientMessage{Kind: clientStart, Game: path})
		message := expectMessage(t, connection, serverError)
		if message.Message == "" {
			t.Errorf("%s was refused without a reason", path)
		}
	}
}

func TestSessionRefusesAMessageItDoesNotUnderstand(t *testing.T) {
	connection, _ := sessionFixture(t)
	expectMessage(t, connection, serverReady)
	// A field that is not part of the protocol is a different page talking, or
	// this one being upgraded underneath the server; either way it is refused
	// rather than half-read.
	if err := connection.WriteText(`{"kind":"key","wiggle":1}`); err != nil {
		t.Fatalf("send: %v", err)
	}
	expectMessage(t, connection, serverError)

	send(t, connection, clientMessage{Kind: "levitate"})
	expectMessage(t, connection, serverError)
}

func TestSessionWritesItsOwnReport(t *testing.T) {
	if !backend.DebugBuild() {
		t.Skip("a release collects no reports; TestTheSessionReportFollowsTheDebugLogRules is that half")
	}
	// The report is written by the side that has the numbers. A page that is
	// only drawing pictures has nothing to say about why a game is slow, so
	// the round trip the browser build makes does not exist here.
	connection, logRoot := sessionFixture(t)
	expectMessage(t, connection, serverReady)
	send(t, connection, clientMessage{Kind: clientStart, Game: "games/skt/canvas.zip"})
	expectMessage(t, connection, serverStarted)

	send(t, connection, clientMessage{Kind: clientReport, ID: 7, Label: "테스트게임"})
	result := expectMessage(t, connection, serverResult)
	if result.ID != 7 {
		t.Errorf("result id = %d, want the request's 7", result.ID)
	}
	report, err := os.ReadFile(result.Message)
	if err != nil {
		t.Fatalf("read the stored report: %v", err)
	}
	if !strings.Contains(string(report), "wfeature session report") {
		t.Fatalf("report = %q", report)
	}
	if !strings.HasPrefix(filepath.Dir(result.Message), logRoot) {
		t.Errorf("the report landed in %s, outside %s", result.Message, logRoot)
	}
}

func TestSessionCheatSearchesAMIDletsObjectGraph(t *testing.T) {
	// The engine sweeps a flat guest address space, which the MIDP runtime does
	// not have — so it builds one over its object graph, and the panel reaches
	// it through the same socket vocabulary the ARM platforms answer.
	connection, _ := sessionFixture(t)
	expectMessage(t, connection, serverReady)
	send(t, connection, clientMessage{Kind: clientStart, Game: "games/skt/canvas.zip"})
	expectMessage(t, connection, serverStarted)

	send(t, connection, clientMessage{Kind: clientCheat, ID: 4, Op: "scan", Type: "u32", Filter: "unknown"})
	scan := expectMessage(t, connection, serverResult)
	if scan.ID != 4 || scan.Cheat == nil || !scan.Cheat.Searchable || scan.Cheat.Count == 0 {
		t.Fatalf("a first scan over a MIDlet's graph found %+v", scan.Cheat)
	}
}

// The page sends the panel's operations and nothing else, so a line of the
// text console is not one of them: its vocabulary reaches further than the
// panel's, and a served page never needs it.
func TestSessionCheatRefusesATextConsoleLine(t *testing.T) {
	connection, _ := sessionFixture(t)
	expectMessage(t, connection, serverReady)
	send(t, connection, clientMessage{Kind: clientStart, Game: "games/skt/canvas.zip"})
	expectMessage(t, connection, serverStarted)

	for id, message := range []clientMessage{
		{Kind: clientCheat, ID: 10, Command: "regions"},
		{Kind: clientCheat, ID: 11, Op: "console", Command: "regions"},
	} {
		send(t, connection, message)
		reply := expectMessage(t, connection, serverError)
		if reply.ID != message.ID || !strings.Contains(reply.Message, "unknown cheat operation") {
			t.Fatalf("console line %d answered %+v", id, reply)
		}
	}
}

// A first unknown-value search the scanner refuses for its size reaches the
// page as an error in the panel's own words, which the page shows as it
// shows every failed request.
func TestCheatScanRefusalCarriesThePanelsWords(t *testing.T) {
	engine := cheat.NewSession(wideCheatMemory{size: 1<<22 + 1})
	_, err := runCheatOperation(engine, "game", clientMessage{Kind: clientCheat, Op: "scan", Type: "u8", Filter: "unknown"})
	if !errors.Is(err, cheat.ErrPanelTooManyCandidates) {
		t.Fatalf("refused scan answered %v, want the panel's words", err)
	}
	// The engine's refusals are said in the panel's words, and only those: any
	// other failure reaches the panel as it is.
	server := newTestServer(t, Options{})
	for err, key := range map[error]string{
		cheat.ErrNoPreviousScan:         "cheat.no-previous-scan",
		cheat.ErrPanelTooManyCandidates: "cheat.too-many",
		cheat.ErrNothingToUndo:          "cheat.nothing-to-undo",
	} {
		if got, want := server.cheatRefusal(fmt.Errorf("scan: %w", err)), pageSentence(t, key); got != want {
			t.Errorf("cheatRefusal(%v) = %q, want %q", err, got, want)
		}
	}
	if got := server.cheatRefusal(errors.New("unknown value type")); got != "unknown value type" {
		t.Errorf("an engine error was reworded: %q", got)
	}
}

// wideCheatMemory is one writable region of zeros, wide enough that an
// unknown-value search over it is refused.
type wideCheatMemory struct{ size uint32 }

func (memory wideCheatMemory) ReadMemory(address uint32, destination []byte) error {
	clear(destination)
	return nil
}

func (memory wideCheatMemory) WriteMemory(address uint32, data []byte) error { return nil }

func (memory wideCheatMemory) Regions() []cheat.Region {
	return []cheat.Region{{Base: 0x1000, Size: memory.size, Label: "heap"}}
}

func TestSessionStopEndsTheGameWithoutClosingTheConnection(t *testing.T) {
	connection, _ := sessionFixture(t)
	expectMessage(t, connection, serverReady)
	send(t, connection, clientMessage{Kind: clientStart, Game: "games/skt/canvas.zip"})
	expectMessage(t, connection, serverStarted)
	send(t, connection, clientMessage{Kind: clientStop})

	// The connection still works, which is what lets a page pick another game
	// without reloading.
	send(t, connection, clientMessage{Kind: clientStart, Game: "games/skt/canvas.zip"})
	expectMessage(t, connection, serverStarted)
}

func TestSessionReportsOnAGameThatIsNoLongerRunning(t *testing.T) {
	if !backend.DebugBuild() {
		t.Skip("a release collects no reports; TestTheSessionReportFollowsTheDebugLogRules is that half")
	}
	// A game that quits the moment it starts is the one worth a report, and it
	// is exactly the one that used to answer "no game is running": the
	// diagnostics went with the session when it was closed. The numbers now
	// outlive the game, and the report says how it ended.
	connection, _ := sessionFixture(t)
	expectMessage(t, connection, serverReady)
	send(t, connection, clientMessage{Kind: clientStart, Game: "games/skt/canvas.zip"})
	expectMessage(t, connection, serverStarted)
	send(t, connection, clientMessage{Kind: clientStop})

	send(t, connection, clientMessage{Kind: clientReport, ID: 11})
	result := expectMessage(t, connection, serverResult)
	if result.Message == "no game is running" {
		t.Fatal("the report was refused after the game ended")
	}
	report, err := os.ReadFile(result.Message)
	if err != nil {
		t.Fatalf("read the stored report: %v", err)
	}
	if !strings.Contains(string(report), "ended: the page stopped the game") {
		t.Errorf("the report does not say how the session ended: %q", report)
	}
}

func TestEmptyCheatAnswersStillCarryTheirFields(t *testing.T) {
	// Zero is an answer. A reset narrows to nothing on purpose, and releasing
	// the last freeze leaves an empty list; if those fields are left out of
	// the JSON the panel renders `undefined` instead of `0` and the operation
	// looks broken. A nil slice must not arrive as `null` either.
	encoded, err := encodeMessage(serverMessage{Kind: serverResult, Cheat: (&cheatResult{}).normalize()})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	var decoded struct {
		Cheat map[string]json.RawMessage `json:"cheat"`
	}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	for field, want := range map[string]string{
		"count":   "0",
		"items":   "[]",
		"frozen":  "[]",
		"watches": "[]",
		"applied": "0",
	} {
		got, ok := decoded.Cheat[field]
		if !ok {
			t.Errorf("an empty answer left out %q entirely", field)
			continue
		}
		if string(got) != want {
			t.Errorf("%s = %s, want %s", field, got, want)
		}
	}
}

func TestSessionEndpointRefusesAPlainRequest(t *testing.T) {
	server := newTestServer(t, Options{})
	recorder := httptest.NewRecorder()
	server.ServeHTTP(recorder, httptest.NewRequest("GET", "/api/session", nil))
	if recorder.Code == 200 {
		t.Fatal("a request that is not an upgrade was accepted")
	}
}

// A frame is encoded through a shared compressor rather than a fresh one per
// picture. The bytes a phone receives cannot change because of it: the pool
// holds scratch space, and a page that decoded the old stream has to decode
// this one.
func TestPooledPNGEncodingMatchesAFreshEncoder(t *testing.T) {
	picture := image.NewRGBA(image.Rect(0, 0, 240, 320))
	for index := range picture.Pix {
		picture.Pix[index] = byte(index * 31)
	}

	var plain bytes.Buffer
	fresh := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := fresh.Encode(&plain, picture); err != nil {
		t.Fatalf("encode without a pool: %v", err)
	}

	pooled := png.Encoder{CompressionLevel: png.BestSpeed, BufferPool: pngBuffers}
	// Twice: the second encode is the one that reuses what the first returned,
	// which is where a compressor carrying state over would show up.
	for attempt := range 2 {
		var out bytes.Buffer
		if err := pooled.Encode(&out, picture); err != nil {
			t.Fatalf("encode %d through the pool: %v", attempt, err)
		}
		if !bytes.Equal(out.Bytes(), plain.Bytes()) {
			t.Fatalf("encode %d through the pool differs: %d bytes against %d",
				attempt, out.Len(), plain.Len())
		}
	}
}

func TestPNGBufferPoolAnswersNothingWithNil(t *testing.T) {
	// Our half of this is the typed Get: an empty sync.Pool answers a nil any,
	// and the encoder reads a nil buffer as "allocate one". Getting the type
	// assertion wrong would panic on the first frame of every session instead.
	//
	// Whether a Put ever comes back is sync.Pool's business and not something
	// to assert on: under the race detector it deliberately never does.
	var pool pngBufferPool
	var _ png.EncoderBufferPool = &pool

	if buffer := pool.Get(); buffer != nil {
		t.Fatal("an empty pool handed out a buffer")
	}
	pool.Put(&png.EncoderBuffer{})
	pool.Get()
}

// The panel polls for write hits on the same interval it refreshes candidates
// on, so what a platform can do has to reach the page before the panel opens
// rather than as an error every interval. Every platform can watch writes now
// — the MIDlet runtime through the interpreter rather than through a core —
// so what this pins is that the answer is carried at all, and that asking for
// hits is a normal answer rather than a refusal.
func TestStartedSaysWhetherThePlatformCanWatchWrites(t *testing.T) {
	connection, _ := sessionFixture(t)
	expectMessage(t, connection, serverReady)

	send(t, connection, clientMessage{Kind: clientStart, Game: "games/skt/canvas.zip"})
	started := expectMessage(t, connection, serverStarted)
	if started.Started == nil {
		t.Fatal("the started message carries no description")
	}
	if !started.Started.CanWatch {
		t.Error("a MIDlet session said it cannot watch writes; the panel would hide a control that works")
	}

	send(t, connection, clientMessage{Kind: clientCheat, Op: "hits"})
	answer := expectMessage(t, connection, serverResult)
	if answer.Cheat == nil || answer.Cheat.Hits == nil {
		t.Fatalf("asking for write hits answered %+v, want an empty list", answer.Cheat)
	}
	if len(answer.Cheat.Hits.Items) != 0 {
		t.Errorf("a session that has watched nothing reported %d writers", len(answer.Cheat.Hits.Items))
	}
}

// The page is told whether a touch would reach the game before it sends one,
// and a touch sent to a game that takes none is dropped rather than answered
// with an error. The fixture here is a MIDlet, which is exactly that case: a
// thumb resting on the canvas must not fill the page's error rail.
func TestATouchIsAnsweredOnlyWhereThereIsSomethingToTouch(t *testing.T) {
	connection, _ := sessionFixture(t)
	expectMessage(t, connection, serverReady)
	send(t, connection, clientMessage{Kind: clientStart, Game: "games/skt/canvas.zip"})
	started := expectMessage(t, connection, serverStarted)
	if started.Started == nil {
		t.Fatal("the started message carries no description")
	}
	if started.Started.CanTouch {
		t.Fatal("a MIDlet session says it takes a touch")
	}
	expectFrame(t, connection)

	// Sent anyway, the way a page that ignored the answer would. The session
	// takes it, says nothing, and carries on — which the next key's picture
	// says and which an error message would now fail.
	send(t, connection, clientMessage{Kind: clientPointer, Action: "press", X: 120, Y: 160})
	send(t, connection, clientMessage{Kind: clientPointer, Action: "drag", X: 121, Y: 161})
	send(t, connection, clientMessage{Kind: clientPointer, Action: "release", X: 121, Y: 161})
	send(t, connection, clientMessage{Kind: clientKey, Action: "press", Code: 148})
	expectFrame(t, connection)
}

// The cause line a session report carries for a game that ended itself keeps
// the platform's own text behind the sentence every profile's report starts
// with. A sweep greps the first half and a person reads the second, so neither
// one may replace the other.
func TestTheEndingCauseKeepsThePlatformsText(t *testing.T) {
	if cause := endedByExit(""); cause != "the game exited" {
		t.Errorf("an ending with nothing to say = %q", cause)
	}
	reason := "run LGT handleCletEvent at 0x1219: MC_knlExit from 0x1959: LGT guest exited"
	cause := endedByExit(reason)
	if !strings.HasPrefix(cause, "the game exited") {
		t.Errorf("the cause no longer starts the way every report does: %q", cause)
	}
	if !strings.Contains(cause, reason) {
		t.Errorf("the cause dropped the platform's text: %q", cause)
	}
}

// The page is told why, not only that. Its run log is where an ending gets
// read afterwards, and a bare "exited" is what left a sweep unable to tell a
// title's first-run restart notice from a title that broke.
func TestTheExitedMessageCarriesItsReason(t *testing.T) {
	encoded, err := encodeMessage(serverMessage{
		Kind:    serverExited,
		Message: "MC_knlExit from 0x1959: LGT guest exited",
	})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	var decoded struct {
		Kind    string `json:"kind"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if decoded.Kind != serverExited {
		t.Fatalf("kind = %q", decoded.Kind)
	}
	if !strings.Contains(decoded.Message, "0x1959") {
		t.Fatalf("the page is not told where the game exited: %q", decoded.Message)
	}
}

// The socket's report command writes into the same directory the debug-log
// route does, so it keeps that route's two rules: a release writes no reports
// at all, and a debug build writes no more than the rate allows.
func TestTheSessionReportFollowsTheDebugLogRules(t *testing.T) {
	connection, logRoot := sessionFixture(t)
	expectMessage(t, connection, serverReady)
	send(t, connection, clientMessage{Kind: clientStart, Game: "games/skt/canvas.zip"})
	expectMessage(t, connection, serverStarted)

	if !backend.DebugBuild() {
		send(t, connection, clientMessage{Kind: clientReport, ID: 5})
		if reply := expectMessage(t, connection, serverError); reply.ID != 5 {
			t.Fatalf("reply = %+v, want the request refused", reply)
		}
		if _, err := os.Stat(logRoot); !os.IsNotExist(err) {
			t.Fatalf("a release wrote into the log directory anyway (%v)", err)
		}
		return
	}

	for attempt := 0; attempt < debugLogBurst; attempt++ {
		id := uint64(attempt + 1)
		// Reports written in one millisecond share a name unless their
		// labels differ, and the count below is of files.
		send(t, connection, clientMessage{Kind: clientReport, ID: id, Label: fmt.Sprint("report", attempt)})
		if reply := expectMessage(t, connection, serverResult); reply.ID != id {
			t.Fatalf("report %d answered %+v", attempt, reply)
		}
	}
	send(t, connection, clientMessage{Kind: clientReport, ID: 99})
	if reply := expectMessage(t, connection, serverError); reply.ID != 99 {
		t.Fatalf("the report over the rate answered %+v", reply)
	}
	entries, err := os.ReadDir(logRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != debugLogBurst {
		t.Fatalf("the log directory holds %d reports, want %d", len(entries), debugLogBurst)
	}
}

func TestQueuedKeysInvalidateIdleWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		data, err := testfixture.KTFNativeSaveArchiveWithoutFrame()
		if err != nil {
			t.Fatal(err)
		}
		game, err := session.Start(t.Context(), data, session.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer game.Close()
		r := &sessionRunner{game: game, gameCtx: t.Context(), commandQueue: newCommandQueue(2)}
		for _, key := range []int32{'1', '2'} {
			r.enqueueCommand(t.Context(), clientMessage{Kind: clientKey, Action: session.KeyPress, Code: key})
		}
		progress, err := game.Tick(t.Context(), tickBudget)
		if err != nil || progress.Wait <= 0 {
			t.Fatalf("idle tick: wait %v, error %v", progress.Wait, err)
		}
		before := time.Now()
		r.drainCommands(t.Context(), progress.Wait)
		if elapsed := time.Since(before); elapsed != 0 || len(r.heldKeys) != 2 {
			t.Fatalf("drained %d keys in %v of idle wait", len(r.heldKeys), elapsed)
		}
		r.drainCommands(t.Context(), progress.Wait)
		if elapsed := time.Since(before); elapsed != progress.Wait {
			t.Fatalf("empty command queue waited %v, want %v", elapsed, progress.Wait)
		}
	})
}

// A key that woke the idle host used to lose its single timer slot to
// the next key before the guest had a chance to read it.
func TestIdleWakeTicksBeforeTheNextKey(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		archive, err := testfixture.SKTCletArchive(testfixture.SKTCletOptions{
			FieldAtStart: true, NumericField: true, TimerKeys: true, LongKey: true,
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		ctx := t.Context()
		game, err := session.Start(ctx, archive, session.Options{Clock: ktf.NewManualClock(time.Time{})})
		if err != nil {
			t.Fatal(err)
		}
		defer game.Close()
		r := &sessionRunner{game: game, gameCtx: ctx, commandQueue: newCommandQueue(2)}
		go r.drainCommands(ctx, time.Second)
		synctest.Wait()
		// Hold dispatch at the slot receive until the second press is
		// waiting and the first press's timer has become due.
		for _, code := range []int32{'1', '3'} {
			r.commands <- clientMessage{Kind: clientKey, Action: session.KeyPress, Code: code}
		}
		if !game.SkipToNextDeadline() {
			t.Fatal("missing timer for the first key")
		}
		r.slots <- struct{}{}
		r.slots <- struct{}{}
		synctest.Wait()
		if _, err := game.Tick(r.inputContext(ctx), tickBudget); err != nil {
			t.Fatal(err)
		}
		r.drainCommands(ctx, 0)
		if !game.SkipToNextDeadline() {
			t.Fatal("missing timer for the second key")
		}
		if _, err := game.Tick(r.inputContext(ctx), tickBudget); err != nil {
			t.Fatal(err)
		}
		got, err := game.Cheat().ReadBytes(testfixture.SKTCletText, 2)
		if err != nil || string(got) != "13" {
			t.Fatalf("timer input = %q, want 13 (error %v)", got, err)
		}
	})
}
