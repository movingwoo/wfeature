package webhost

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/session"
)

// savePackFixture stands up a server over a real archive and a save tree with
// something in it. The archive is the platform package's own fixture rather
// than a copy: what identifies a save here is the bytes of a game this build
// can actually open, so a stand-in would be testing the stand-in.
func savePackFixture(t *testing.T) (server *Server, directory string, identity [32]byte, game string) {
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
	server = newTestServer(t, Options{
		GameRoot: gameRoot,
		SaveRoot: filepath.Join(root, "savedata", "ktf"),
	})
	summary, err := session.Inspect(archive)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	directory = server.saveDirectory(summary.Platform, summary.SaveOwner)
	if directory == "" {
		t.Fatalf("the fixture has no save directory")
	}
	return server, directory, backend.SaveIdentity(archive), "games/skt/canvas.zip"
}

// savePackSaves is the tree a fixture starts from. `rms/.index` is in it on
// purpose: it is what says a record store exists at all, and it is the entry a
// backup that skipped dotted names would silently drop.
var savePackSaves = map[string]string{
	"rms/.index": "slot0\nslot1\n",
	"rms/slot0":  "the first save",
	"rms/slot1":  "the second save",
	"fs/deep/x":  "a file the guest wrote",
}

func writeSavePackSaves(t *testing.T, directory string) {
	t.Helper()
	store := backend.NewDirectorySaveStore(directory)
	for key, value := range savePackSaves {
		if err := store.StoreSave(key, []byte(value)); err != nil {
			t.Fatalf("seed %q: %v", key, err)
		}
	}
}

func savePackRequest(t *testing.T, server *Server, method, game string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	target := "/api/savepack?" + savePackQuery + "=" + game
	request := httptest.NewRequest(method, target, strings.NewReader(string(body)))
	recorder := httptest.NewRecorder()
	server.ServeHTTP(recorder, request)
	return recorder
}

func TestSaveListingAndExportReportTreeOverBudget(t *testing.T) {
	server, directory, _, game := savePackFixture(t)
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(directory, "state")
	if err := os.WriteFile(entry, nil, 0600); err != nil {
		t.Fatal(err)
	}
	// Sparse metadata reaches the byte budget without writing a large fixture.
	if err := os.Truncate(entry, 64<<20); err != nil {
		t.Fatal(err)
	}
	for _, reply := range []*httptest.ResponseRecorder{
		get(t, server, "/api/saves/skt/"+url.PathEscape(filepath.Base(directory))),
		savePackRequest(t, server, http.MethodGet, game, nil),
	} {
		if reply.Code != http.StatusRequestEntityTooLarge || reply.Body.String() != pageSentence(t, "savepack.tree-too-large") {
			t.Errorf("over-budget response: %d (%d bytes)", reply.Code, reply.Body.Len())
		}
	}
}

func TestSavePackExportsAndImportsOneGamesSaves(t *testing.T) {
	server, directory, identity, game := savePackFixture(t)
	writeSavePackSaves(t, directory)

	exported := savePackRequest(t, server, http.MethodGet, game, nil)
	if exported.Code != http.StatusOK {
		t.Fatalf("export status = %d, body %q", exported.Code, exported.Body.String())
	}
	if got := exported.Header().Get("Content-Type"); got != "application/octet-stream" {
		t.Errorf("content type = %q", got)
	}
	if got := exported.Header().Get("Content-Disposition"); !strings.Contains(got, savePackExtension) {
		t.Errorf("disposition = %q, want it to name the file", got)
	}
	container := exported.Body.Bytes()

	pack, err := backend.DecodeSavePack(container)
	if err != nil {
		t.Fatalf("the exported container did not decode: %v", err)
	}
	if pack.Identity != identity {
		t.Errorf("the container does not carry the archive's identity")
	}
	if len(pack.Entries) != len(savePackSaves) {
		t.Fatalf("exported %d entries, want %d", len(pack.Entries), len(savePackSaves))
	}
	for _, entry := range pack.Entries {
		if want, ok := savePackSaves[entry.Key]; !ok || string(entry.Data) != want {
			t.Errorf("entry %q is %q", entry.Key, entry.Data)
		}
	}

	// The tree is emptied, so what the import restores can only have come from
	// the container.
	if err := os.RemoveAll(directory); err != nil {
		t.Fatal(err)
	}
	imported := savePackRequest(t, server, http.MethodPost, game, container)
	if imported.Code != http.StatusOK {
		t.Fatalf("import status = %d, body %q", imported.Code, imported.Body.String())
	}
	var result savePackResult
	if err := json.Unmarshal(imported.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode the import result: %v", err)
	}
	if result.Written != len(savePackSaves) || result.Removed != 0 {
		t.Errorf("import wrote %d and removed %d", result.Written, result.Removed)
	}
	store := backend.NewDirectorySaveStore(directory)
	for key, want := range savePackSaves {
		got, ok := store.LoadSave(key)
		if !ok || string(got) != want {
			t.Errorf("%q came back as %q/%v", key, got, ok)
		}
	}
}

// The two refusals are the whole reason the container has a header. Answering
// the same thing to both would send someone hunting for another copy of a file
// that was never theirs, or retrying one that will never load — so they are
// different statuses and different sentences.
func TestSavePackRefusesAnotherGamesBackupAndADamagedOne(t *testing.T) {
	server, directory, _, game := savePackFixture(t)
	writeSavePackSaves(t, directory)
	container := savePackRequest(t, server, http.MethodGet, game, nil).Body.Bytes()

	t.Run("another game", func(t *testing.T) {
		// The identity is the 32 bytes at offset 10; changing one of them is
		// exactly "this backup is somebody's real save, of a different game".
		// The checksum is over the payload, so the container is still intact.
		other := append([]byte(nil), container...)
		other[10] ^= 0xff
		if _, err := backend.DecodeSavePack(other); err != nil {
			t.Fatalf("the edited container should still decode: %v", err)
		}
		recorder := savePackRequest(t, server, http.MethodPost, game, other)
		if recorder.Code != http.StatusConflict {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusConflict)
		}
		if !saysSentence(t, "savepack.other-game", recorder.Body.String()) {
			t.Errorf("body = %q, want it to say this is another game's backup", recorder.Body.String())
		}
	})

	t.Run("damaged", func(t *testing.T) {
		damaged := append([]byte(nil), container...)
		damaged[len(damaged)-1] ^= 0x01
		recorder := savePackRequest(t, server, http.MethodPost, game, damaged)
		if recorder.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusUnprocessableEntity)
		}
		if !saysSentence(t, "savepack.damaged", recorder.Body.String()) {
			t.Errorf("body = %q, want it to say the file is damaged", recorder.Body.String())
		}
	})

	t.Run("not a backup at all", func(t *testing.T) {
		recorder := savePackRequest(t, server, http.MethodPost, game, []byte("this is a photograph"))
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusBadRequest)
		}
		if !saysSentence(t, "savepack.not-a-backup", recorder.Body.String()) {
			t.Errorf("body = %q", recorder.Body.String())
		}
	})

	// Nothing above reached the tree: a refused import leaves the save it was
	// pointed at exactly as it was.
	store := backend.NewDirectorySaveStore(directory)
	for key, want := range savePackSaves {
		if got, ok := store.LoadSave(key); !ok || string(got) != want {
			t.Errorf("a refused import changed %q", key)
		}
	}
}

// An earlier build's backup of a converted folder that held nothing but the
// record of its names is one entry long, so it passed the refusal of an empty
// backup, and that entry is no save: the restore wrote nothing, removed every
// save and answered success. It is refused as an empty one is.
func TestSavePackRefusesABackupOfOnlyTheNamesRecord(t *testing.T) {
	server, directory, identity, game := savePackFixture(t)
	writeSavePackSaves(t, directory)
	container, err := backend.EncodeSavePack(backend.SavePack{Identity: identity, Entries: []backend.SaveEntry{
		{Key: ".wfeature-names#1", Data: []byte("wfeature save names 1\nencoded\n")},
	}})
	if err != nil {
		t.Fatal(err)
	}
	recorder := savePackRequest(t, server, http.MethodPost, game, container)
	if recorder.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want %d; body %q", recorder.Code, http.StatusUnprocessableEntity, recorder.Body.String())
	}
	if !saysSentence(t, "savepack.backup-empty", recorder.Body.String()) {
		t.Errorf("body = %q, want it to say the backup is empty", recorder.Body.String())
	}
	store := backend.NewDirectorySaveStore(directory)
	for key, want := range savePackSaves {
		if got, ok := store.LoadSave(key); !ok || string(got) != want {
			t.Errorf("the refused import changed %q", key)
		}
	}
}

// A restore is the moment the backup describes. An entry that is in the tree
// and not in the backup came from a later point in the story, and leaving it
// beside the restored entries builds a state the game never wrote.
func TestSavePackImportReplacesWhatIsThere(t *testing.T) {
	server, directory, _, game := savePackFixture(t)
	writeSavePackSaves(t, directory)
	container := savePackRequest(t, server, http.MethodGet, game, nil).Body.Bytes()

	store := backend.NewDirectorySaveStore(directory)
	if err := store.StoreSave("rms/slot2", []byte("saved after the backup")); err != nil {
		t.Fatal(err)
	}

	review := savePackReview(t, server, game, container)
	recorder := savePackCommit(server, game, container, review.Token)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body %q", recorder.Code, recorder.Body.String())
	}
	var result savePackResult
	if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Removed != 1 {
		t.Errorf("removed %d, want 1", result.Removed)
	}
	if _, ok := store.LoadSave("rms/slot2"); ok {
		t.Errorf("an entry the backup does not name survived the restore")
	}
}

// An export writes nothing, so the claim's defect — two writers on one
// directory — cannot reach it, and refusing would refuse the page against its
// own running game. An import writes, so it takes the claim a save API write
// takes and is refused with the holder's name.
func TestSavePackExportIsFreeWhileImportTakesTheClaim(t *testing.T) {
	server, directory, _, game := savePackFixture(t)
	writeSavePackSaves(t, directory)
	container := savePackRequest(t, server, http.MethodGet, game, nil).Body.Bytes()

	if claimed, holder := server.claimSaveDirectory(directory, "the game in another tab"); !claimed {
		t.Fatalf("could not take the claim: held by %q", holder)
	}
	defer server.releaseSaveDirectory(directory)

	exported := savePackRequest(t, server, http.MethodGet, game, nil)
	if exported.Code != http.StatusOK {
		t.Errorf("an export under a running game was refused: %d %q", exported.Code, exported.Body.String())
	}

	imported := savePackRequest(t, server, http.MethodPost, game, container)
	if imported.Code != http.StatusConflict {
		t.Fatalf("import status = %d, want %d", imported.Code, http.StatusConflict)
	}
	if !strings.Contains(imported.Body.String(), "the game in another tab") {
		t.Errorf("body = %q, want it to name the holder", imported.Body.String())
	}
}

// The refusal above must not outlive the window it names. Parking is what
// survives a page reload, so a parked holder refused every reload the person
// tried while the message told them to stop a game in a window that was
// already gone — and the import buttons sit on the screen where that game's
// own parked session is the likeliest holder. A parked holder is taken over
// here, the way starting the game already takes it over.
func TestSavePackImportTakesOverAParkedHolder(t *testing.T) {
	server, directory, _, game := savePackFixture(t)
	writeSavePackSaves(t, directory)
	container := savePackRequest(t, server, http.MethodGet, game, nil).Body.Bytes()

	if claimed, holder := server.claimSaveDirectory(directory, "this game, in a tab that is gone"); !claimed {
		t.Fatalf("could not take the claim: held by %q", holder)
	}
	server.markSaveDirectoryParked(directory, true)

	imported := savePackRequest(t, server, http.MethodPost, game, container)
	if imported.Code != http.StatusOK {
		t.Fatalf("import under a parked holder gave %d %q, want %d",
			imported.Code, imported.Body.String(), http.StatusOK)
	}
	// The import releases what it took, so nothing is left holding the
	// directory — a second import in a row has to work as well.
	if again := savePackRequest(t, server, http.MethodPost, game, container); again.Code != http.StatusOK {
		t.Errorf("a second import gave %d %q", again.Code, again.Body.String())
	}
}

func TestSavePackRefusedRestoreKeepsParkedHolder(t *testing.T) {
	s, dir, _, game := savePackFixture(t)
	writeSavePackSaves(t, dir)
	pack := savePackRequest(t, s, "GET", game, nil).Body.Bytes()
	if claimed, holder := s.claimSaveDirectory(dir, "parked game"); !claimed {
		t.Fatalf("claim held by %q", holder)
	}
	defer s.releaseSaveDirectory(dir)
	s.markSaveDirectoryParked(dir, true)
	plan := savePackReview(t, s, game, pack)
	store := backend.NewDirectorySaveStore(dir)
	if err := store.StoreSave("rms/slot0", []byte("new progress")); err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{plan.Token, ""} {
		if got := savePackCommit(s, game, pack, token); got.Code != http.StatusConflict {
			t.Fatalf("refusal status %d", got.Code)
		}
		if s.claimCount() != 1 {
			t.Fatal("refused restore evicted the parked game")
		}
	}
	if got, ok := store.LoadSave("rms/slot0"); !ok || string(got) != "new progress" {
		t.Fatalf("changed parked save: %q, %v", got, ok)
	}
	plan = savePackReview(t, s, game, pack)
	if got := savePackCommit(s, game, pack, plan.Token); got.Code != http.StatusOK || s.claimCount() != 0 {
		t.Fatalf("confirmed restore status %d, claims %d", got.Code, s.claimCount())
	}
}

// An empty backup is worse than no backup: it is a file the person keeps,
// believing their progress is in it.
func TestSavePackWillNotExportAGameThatHasNeverSaved(t *testing.T) {
	server, _, _, game := savePackFixture(t)
	recorder := savePackRequest(t, server, http.MethodGet, game, nil)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusNotFound)
	}
	if !saysSentence(t, "savepack.empty", recorder.Body.String()) {
		t.Errorf("body = %q", recorder.Body.String())
	}
}

func TestSavePackRefusesAGameOutsideTheGameRoot(t *testing.T) {
	server, _, _, _ := savePackFixture(t)
	for _, game := range []string{"", "games/../../etc/passwd", "not-games/x.zip", "games/missing.zip"} {
		recorder := savePackRequest(t, server, http.MethodGet, game, nil)
		if recorder.Code != http.StatusBadRequest {
			t.Errorf("game %q gave %d, want %d", game, recorder.Code, http.StatusBadRequest)
		}
	}
}

func TestSavePackRejectsOtherMethods(t *testing.T) {
	server, _, _, game := savePackFixture(t)
	recorder := savePackRequest(t, server, http.MethodDelete, game, nil)
	if recorder.Code != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want %d", recorder.Code, http.StatusMethodNotAllowed)
	}
}

// The save API listed every entry except the dotted ones, which loses the
// state that says a save exists: `rms/.index` is what makes a MIDP record
// store visible at all, and the file layers keep `.removed`, `.created` and
// `.dirs`. The rule it wanted was "not a temporary file", and a leading dot is
// not that rule.
func TestSaveAPIListsTheDottedStateAndNotTheTemporaries(t *testing.T) {
	saveRoot := filepath.Join(t.TempDir(), "ktf")
	server := newTestServer(t, Options{SaveRoot: saveRoot})
	ownerRoot := filepath.Join(filepath.Dir(saveRoot), "skt", "0102DD43")
	if err := os.MkdirAll(filepath.Join(ownerRoot, "rms"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"rms/.index":           "slot0\n",
		"rms/slot0":            "records",
		"rms/.slot0.418304559": "half a save",
	} {
		if err := os.WriteFile(filepath.Join(ownerRoot, filepath.FromSlash(name)), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	listed := get(t, server, "/api/saves/skt/0102DD43")
	if listed.Code != http.StatusOK {
		t.Fatalf("status = %d", listed.Code)
	}
	var response saveResponse
	if err := json.Unmarshal(listed.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if _, ok := response.Saves["rms/.index"]; !ok {
		t.Errorf("the record store index is missing from the listing: %v", keysOf(response.Saves))
	}
	if _, ok := response.Saves["rms/slot0"]; !ok {
		t.Errorf("an ordinary save is missing: %v", keysOf(response.Saves))
	}
	if _, ok := response.Saves["rms/.slot0.418304559"]; ok {
		t.Errorf("a leftover temporary file was listed as a save")
	}
}

func keysOf(saves map[string]string) []string {
	names := make([]string, 0, len(saves))
	for name := range saves {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// An export never writes an empty backup — a game that has not saved is told
// so instead — so an empty one arriving at the import is not a backup this
// build made. Restoring it would remove every save the game has and report
// success, so it is refused and the saves stay.
func TestSavePackImportRefusesABackupWithNothingInIt(t *testing.T) {
	server, directory, identity, game := savePackFixture(t)
	writeSavePackSaves(t, directory)
	empty, err := backend.EncodeSavePack(backend.SavePack{Identity: identity})
	if err != nil {
		t.Fatal(err)
	}
	recorder := savePackRequest(t, server, http.MethodPost, game, empty)
	if recorder.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, body %q; want 422", recorder.Code, recorder.Body.String())
	}
	store := backend.NewDirectorySaveStore(directory)
	for key, value := range savePackSaves {
		if data, ok := store.LoadSave(key); !ok || string(data) != value {
			t.Fatalf("%s is %q/%v after the refusal, want the save that was there", key, data, ok)
		}
	}
}

// A second application can use the same owner directory after the first
// releases its claim. Its writes must be visible before the import commits.
func savePackRecovery(s *Server, game string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", "/api/savepack/recovery?game="+game, nil)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

func TestSavePackSharedOwnerRecovery(t *testing.T) {
	s, dir, id, game := savePackFixture(t)
	// A second archive with a distinct identity retains the declared save owner.
	sibling, err := os.ReadFile(filepath.Join(s.gameRoot, "skt", "canvas.zip"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasSuffix(sibling, []byte{0, 0}) {
		t.Fatal("expected a fixture without a ZIP comment")
	}
	sibling[len(sibling)-2] = 1
	sibling = append(sibling, 'b')
	if err := os.WriteFile(filepath.Join(s.gameRoot, "skt", "sibling.zip"), sibling, 0600); err != nil {
		t.Fatal(err)
	}
	const other = "games/skt/sibling.zip"
	summary, err := session.Inspect(sibling)
	if err != nil || backend.SaveIdentity(sibling) == id || s.saveDirectory(summary.Platform, summary.SaveOwner) != dir {
		t.Fatalf("distinct archive must share the fixture's directory: %v", err)
	}
	store := backend.NewDirectorySaveStore(dir)
	if err := store.StoreSaves(map[string][]byte{"one": []byte("old"), "same": []byte("keep")}); err != nil {
		t.Fatal(err)
	}
	pack := savePackRequest(t, s, "GET", game, nil).Body.Bytes()
	otherPack, err := backend.EncodeSavePack(backend.SavePack{Identity: backend.SaveIdentity(sibling), Entries: []backend.SaveEntry{
		{Key: "one", Data: []byte("new")}, {Key: "same", Data: []byte("keep")}, {Key: "other/slot", Data: []byte("other")},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if got := savePackCommit(s, other, otherPack, savePackReview(t, s, other, otherPack).Token); got.Code != 200 {
		t.Fatalf("second application import: %d", got.Code)
	}
	if got := savePackRequest(t, s, "POST", other, pack); got.Code != 409 {
		t.Fatal("wrong archive accepted")
	}
	prior := savePackRecovery(s, other)
	if prior.Code != 200 {
		t.Fatal("missing recovery for second application")
	}
	original := func() {
		t.Helper()
		for key, want := range map[string]string{"one": "new", "same": "keep", "other/slot": "other"} {
			if b, ok := store.LoadSave(key); !ok || string(b) != want {
				t.Fatalf("%s changed without consent", key)
			}
		}
	}
	if got := savePackRequest(t, s, "POST", game, pack); got.Code != 409 {
		t.Fatalf("unreviewed replacement returned %d", got.Code)
	}
	original()
	preview := savePackReview(t, s, game, pack)
	if preview.Removed != 1 || preview.Overwritten != 1 || preview.Owner != filepath.Base(dir) || len(preview.Token) != 64 ||
		!slices.Equal(preview.RemoveKeys, []string{"other/slot"}) || !slices.Equal(preview.OverwriteKeys, []string{"one"}) {
		t.Fatalf("preview: %+v", preview)
	}
	original()
	if got := savePackRecovery(s, game); got.Code != 404 {
		t.Fatal("preview wrote a recovery file")
	}
	changed, err := backend.EncodeSavePack(backend.SavePack{Identity: id, Entries: []backend.SaveEntry{{Key: "one", Data: []byte("bad")}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := savePackCommit(s, game, changed, preview.Token); got.Code != 409 {
		t.Fatalf("changed import: %d", got.Code)
	}
	original()
	if err := store.StoreSave("other/slot", []byte("later")); err != nil {
		t.Fatal(err)
	}
	if got := savePackCommit(s, game, pack, preview.Token); got.Code != 409 {
		t.Fatalf("stale preview: %d", got.Code)
	}
	if got, _ := store.LoadSave("other/slot"); string(got) != "later" {
		t.Fatal("stale restore removed intervening save")
	}
	review := savePackReview(t, s, game, pack)
	if got := savePackCommit(s, game, pack, review.Token); got.Code != 200 {
		t.Fatalf("confirmed restore: %d %s", got.Code, got.Body)
	}
	if _, ok := store.LoadSave("other/slot"); ok {
		t.Fatal("unexpected merged state")
	}
	if got, _ := store.LoadSave("one"); string(got) != "old" {
		t.Fatal("restore did not apply")
	}
	if got := savePackRecovery(s, other); got.Code != 200 || !bytes.Equal(got.Body.Bytes(), prior.Body.Bytes()) {
		t.Fatal("sibling recovery overwritten")
	}
	recovery := savePackRecovery(s, game)
	if recovery.Code != 200 || recovery.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("recovery: %d", recovery.Code)
	}
	data := recovery.Body.Bytes()
	p, err := backend.DecodeSavePack(data)
	if err != nil || p.Identity != id || len(p.Entries) != 3 {
		t.Fatalf("recovery pack: %v", err)
	}
	reapply := savePackReview(t, s, game, data)
	if got := savePackCommit(s, game, data, reapply.Token); got.Code != 200 {
		t.Fatalf("restore recovery: %d", got.Code)
	}
	if got, _ := store.LoadSave("other/slot"); string(got) != "later" {
		t.Fatal("second application's latest save was lost")
	}
	if got, _ := store.LoadSave("one"); string(got) != "new" {
		t.Fatal("overwritten file was lost")
	}
}

type saveReview struct {
	Token         string   `json:"token"`
	Owner         string   `json:"owner"`
	Removed       int      `json:"removed"`
	Overwritten   int      `json:"overwritten"`
	RemoveKeys    []string `json:"remove_keys"`
	OverwriteKeys []string `json:"overwrite_keys"`
}

func savePackReview(t *testing.T, s *Server, game string, data []byte) saveReview {
	t.Helper()
	req := httptest.NewRequest("POST", "/api/savepack/preview?game="+game, bytes.NewReader(data))
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	var p saveReview
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &p) != nil || p.Token == "" {
		t.Fatalf("review status %d: %s", rec.Code, rec.Body)
	}
	return p
}

func savePackCommit(s *Server, game string, data []byte, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/api/savepack?game="+game, bytes.NewReader(data))
	req.Header.Set("X-Save-Preview", token)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

func TestSavePackRecoveryFailurePreservesTree(t *testing.T) {
	s, dir, id, game := savePackFixture(t)
	writeSavePackSaves(t, dir)
	pack := savePackRequest(t, s, "GET", game, nil).Body.Bytes()
	store := backend.NewDirectorySaveStore(dir)
	if err := store.StoreSave("rms/slot0", []byte("last")); err != nil {
		t.Fatal(err)
	}
	plan := savePackReview(t, s, game, pack)
	obstacle := filepath.Join(filepath.Dir(dir), ".wfeature-quicksave", "owners", filepath.Base(dir), fmt.Sprintf("%x.restore.wfs", id))
	if err := os.MkdirAll(obstacle, 0700); err != nil {
		t.Fatal(err)
	}
	if got := savePackCommit(s, game, pack, plan.Token); got.Code != 500 {
		t.Fatalf("commit status = %d", got.Code)
	}
	if got, _ := store.LoadSave("rms/slot0"); string(got) != "last" {
		t.Fatal("wrote before recovery was safe")
	}
}

func TestSharedSavePackReviewAndRecoveryStayInTheirAccount(t *testing.T) {
	s, _ := sharedHost(t)
	const game = "?game=games/ktf/checkpoint.zip"
	const restore = "/api/savepack" + game
	const preview = "/api/savepack/preview" + game
	const recovery = "/api/savepack/recovery" + game
	if accountRequest(s, "POST", preview, nil, nil).Code != 401 || accountRequest(s, "GET", recovery, nil, nil).Code != 401 {
		t.Fatal("anonymous backup access")
	}
	a, b := signIn(t, s, "register", "first"), signIn(t, s, "register", "second")
	var pack []byte
	for _, cookie := range []*http.Cookie{a, b} {
		put := func(value string) {
			if got := accountRequest(s, "PUT", "/api/saves/ktf/P0001/slot", []byte(value), cookie); got.Code != 204 {
				t.Fatalf("write: %d", got.Code)
			}
		}
		put("first")
		got := accountRequest(s, "GET", restore, nil, cookie)
		if got.Code != 200 {
			t.Fatalf("export: %d", got.Code)
		}
		pack = got.Body.Bytes()
		put("second")
	}
	current := accountRequest(s, "GET", restore, nil, a).Body.Bytes()
	var plan saveReview
	got := accountRequest(s, "POST", preview, pack, a)
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &plan) != nil || plan.Overwritten != 1 || plan.Removed != 0 {
		t.Fatal("expected one replacement")
	}
	apply := func(cookie *http.Cookie) int {
		req := httptest.NewRequest("POST", "https://shared.example"+restore, bytes.NewReader(pack))
		req.AddCookie(cookie)
		req.Header.Set("X-Save-Preview", plan.Token)
		response := httptest.NewRecorder()
		s.ServeHTTP(response, req)
		return response.Code
	}
	if apply(b) != 409 || apply(a) != 200 {
		t.Fatal("preview was not bound to the account")
	}
	if got := accountRequest(s, "GET", recovery, nil, b); got.Code != 404 {
		t.Fatal("another account can see the recovery copy")
	}
	if got := accountRequest(s, "GET", recovery, nil, a); got.Code != 200 || !bytes.Equal(current, got.Body.Bytes()) {
		t.Fatal("account recovery differs from previous export")
	}
	if got := accountRequest(s, "GET", restore, nil, b); !bytes.Equal(current, got.Body.Bytes()) {
		t.Fatal("second account was changed")
	}
}
