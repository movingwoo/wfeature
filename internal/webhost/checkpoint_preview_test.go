package webhost

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/movingwoo/wfeature/internal/backend"
)

func TestCheckpointPreviewRejectsReplacedArchiveDuringPlay(t *testing.T) {
	root := t.TempDir()
	const game = "games/skt/checkpoint.zip"
	const route = "/api/checkpoint/preview?game=" + game
	server := checkpointServer(t, root)
	r := &sessionRunner{server: server, frames: make(chan pendingFrame, 1), outText: make(chan outboundMessage, 64)}
	t.Cleanup(r.stopGame)
	start := func(archive []byte) string {
		t.Helper()
		writeCheckpointGame(t, root, "skt", archive)
		r.startGame(t.Context(), clientMessage{Kind: clientStart, Game: game})
		if r.game == nil {
			t.Fatalf("start: %+v", readCheckpointReplies(t, r))
		}
		if r.started.ArchiveID != fmt.Sprintf("%x", r.game.ArchiveIdentity()) {
			t.Fatal("session announced the wrong archive")
		}
		return r.started.ArchiveID
	}
	preview := func(query string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		server.ServeHTTP(w, httptest.NewRequest(http.MethodGet, route+query, nil))
		if w.Code != want {
			t.Fatalf("preview %q returned %d, want %d", query, w.Code, want)
		}
	}
	replacement := checkpointSKTBrowserArchive(t, "sgs")
	other := start(replacement)
	r.quickSave(t.Context(), clientMessage{Kind: clientQuickSave})
	r.stopGame()
	live := start(checkpointSKTBrowserArchive(t, "java"))
	writeCheckpointGame(t, root, "skt", replacement)
	r.quickSave(t.Context(), clientMessage{Kind: clientQuickSave})
	preview("", http.StatusOK)
	preview("&archive_id="+other, http.StatusOK)
	preview("&archive_id="+live, http.StatusNoContent)
	writeCheckpointGame(t, root, "skt", checkpointSKTBrowserArchive(t, "java"))
	preview("&archive_id="+live, http.StatusOK)
}

func TestCheckpointPreviewAfterSave(t *testing.T) {
	root := t.TempDir()
	writeCheckpointGame(t, root, "skt", checkpointSKTBrowserArchive(t, "java"))
	const game = "games/skt/checkpoint.zip"
	const url = "/api/checkpoint/preview?game=" + game
	server := checkpointServer(t, root)
	request := func(method string, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		server.ServeHTTP(w, httptest.NewRequest(method, url, nil))
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("preview returned %d, %v, want %d without caching", w.Code, w.Header(), want)
		}
		return w
	}
	request(http.MethodPost, http.StatusMethodNotAllowed)
	request(http.MethodGet, http.StatusNoContent)
	r := &sessionRunner{server: server, frames: make(chan pendingFrame, 1), outText: make(chan outboundMessage, 64)}
	r.startGame(t.Context(), clientMessage{Kind: clientStart, Game: game, ID: 1})
	t.Cleanup(r.stopGame)
	if r.game == nil {
		t.Fatalf("start: %+v", readCheckpointReplies(t, r))
	}
	r.quickSave(t.Context(), clientMessage{Kind: clientQuickSave, ID: 2})
	if !r.started.HasCheckpoint {
		t.Fatalf("save: %+v", readCheckpointReplies(t, r))
	}
	server = checkpointServer(t, root)
	if w := request(http.MethodHead, http.StatusOK); w.Body.Len() != 0 {
		t.Fatal("HEAD returned preview bytes")
	}
	w := request(http.MethodGet, http.StatusOK)
	var reply struct {
		SavedAt time.Time `json:"saved_at"`
		Image   []byte    `json:"image"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || time.Since(reply.SavedAt).Abs() > time.Minute {
		t.Fatalf("preview timestamp = %v, %v", reply.SavedAt, err)
	}
	img, err := png.Decode(bytes.NewReader(reply.Image))
	if err != nil {
		t.Fatal(err)
	}
	b := img.Bounds()
	red, green, blue, _ := img.At(1, 1).RGBA()
	if max(b.Dx(), b.Dy()) > 160 || red>>8 != 18 || green>>8 != 52 || blue>>8 != 86 {
		t.Fatalf("thumbnail size = %v, first pixel = %x %x %x", b, red, green, blue)
	}
	store := backend.NewDirectorySaveStore(r.saveDirectory)
	id := r.game.ArchiveIdentity()
	slot, found, err := store.LoadCheckpoint(id)
	if err != nil || !found {
		t.Fatalf("missing slot: %v", err)
	}
	for _, picture := range [][]byte{nil, []byte("not a PNG")} {
		if err := store.StoreCheckpointWithPreview(id, slot, picture); err != nil {
			t.Fatal(err)
		}
		w := request(http.MethodGet, http.StatusOK)
		if !bytes.Contains(w.Body.Bytes(), []byte(`"saved_at"`)) || bytes.Contains(w.Body.Bytes(), []byte(`"image"`)) {
			t.Fatal("a missing or unreadable image should leave only the timestamp")
		}
	}
}

func TestCheckpointPreviewBelongsToTheSignedInAccount(t *testing.T) {
	server, addr := sharedHost(t)
	a, b := signIn(t, server, "register", "first"), signIn(t, server, "register", "second")
	socket := accountSocket(t, addr, a)
	send(t, socket, clientMessage{Kind: clientStart, Game: sharedFixtureGame, ID: 1})
	expectMessage(t, socket, serverStarted)
	expectFrame(t, socket)
	send(t, socket, clientMessage{Kind: clientQuickSave, ID: 2})
	expectMessage(t, socket, serverResult)
	const route = "/api/checkpoint/preview?game=" + sharedFixtureGame
	if got := accountRequest(server, "GET", route, nil, a); got.Code != http.StatusOK || !bytes.Contains(got.Body.Bytes(), []byte(`"saved_at"`)) {
		t.Fatalf("owner preview: %d", got.Code)
	}
	if got := accountRequest(server, "GET", route, nil, b); got.Code != http.StatusNoContent || got.Body.Len() != 0 {
		t.Fatalf("foreign preview: %d, %d bytes", got.Code, got.Body.Len())
	}
}
