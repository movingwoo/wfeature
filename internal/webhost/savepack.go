package webhost

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/session"
)

// Taking a save off this machine, and putting one back.
//
// The save tree is on the server and the page never sees it. On a desktop that
// is merely opaque; on a phone it is unreachable — the same reason a game has
// to arrive over the socket (see upload.go) applies to a save that wants to
// leave. A player who reinstalls, changes machines, or moves from a phone to a
// desktop has no way to carry their progress with them, and no way to keep a
// copy of it anywhere.
//
// So one route in each direction, over the same socket everything else uses,
// carrying `internal/backend`'s container. What the container is for and why it
// refuses what it refuses is written there; what is decided here is who may
// read and write the tree while a game is running.
//
// **An export is not arbitrated. An import is, exactly as a save API write is.**
//
// The claim in saveclaim.go exists for one defect: two writers on one directory,
// where a session reads the files when the guest asks and writes them back
// whole, so the second one to write wins and the first player's progress is
// gone with nothing reported. An export writes nothing, so that defect cannot
// reach it — and refusing an export would refuse the page against its own
// running game, which is the sequence the two second grace was added to
// prevent, with no grace that could help here because the game is deliberately
// still running. The backend now holds a directory transaction lock across
// recovery and the complete export walk, so it cannot split a StoreSaves batch
// or the recovery of a replacement an earlier build left. Separate guest
// StoreSave calls remain separate transactions; an export can still land
// between those calls. Where the save location cannot hold a file lock, that
// transaction excludes this process's own writers and no other's.
//
// An import writes, so it takes the claim the save API takes —
// `holdSaveDirectory`, for the length of the write. A restore landing under a
// running game would be erased at that game's next commit with nothing
// reported anywhere, which is the original defect arriving by a third road, so
// a live holder refuses it. A **parked** holder is closed and taken over, the
// way starting the game already does: parking is what survives a reload, so
// refusing it was a refusal no reload could clear, on the one screen where the
// game's own parked session is the likeliest thing holding the directory.

// savePackQuery names the game whose saves are being carried. It is the same
// string `games.json` handed the page, percent-encoding and all, checked here
// the way every other route checks it: this is not a way around the game root.
const savePackQuery = "game"

// savePackExtension is what an exported file is called. It is not `.zip` or
// `.bin` on purpose — the file has one meaning and a name that says so keeps
// somebody from unpacking it, editing it, and finding the checksum refuses it.
const savePackExtension = ".wfs"

// maxSavePackUpload bounds an imported container. Saves of this era are
// kilobytes; this is the same kind of generous ceiling maxGameUpload is, and it
// is here so a phone cannot be asked to hold an arbitrary body in memory.
const maxSavePackUpload = backend.MaxSavePackSize

// serveSavePack answers both directions:
//
//	GET  /api/savepack?game=<path>   -> the container for that game's saves
//	GET  /api/savepack/recovery?game=<path>  last copy before replacement
//	POST /api/savepack/preview?game=<path>   compare a backup without taking the claim
//	POST /api/savepack?game=<path>   confirm with X-Save-Preview
func (s *Server) serveSavePack(writer http.ResponseWriter, request *http.Request, paths savePaths) {
	if request.URL.Path == "/api/savepack/recovery" && request.Method != http.MethodGet && request.Method != http.MethodHead {
		writeError(writer, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	if request.URL.Path == "/api/savepack/preview" && request.Method != http.MethodPost {
		writeError(writer, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	switch request.Method {
	case http.MethodGet, http.MethodHead:
		s.exportSavePack(writer, request, paths)
	case http.MethodPost:
		s.importSavePack(writer, request, paths)
	default:
		writeError(writer, http.StatusMethodNotAllowed, "Method Not Allowed")
	}
}

// savePackTarget resolves the query into everything both directions need: the
// archive's identity, the directory its saves live in, and a name for the file.
// Every refusal it answers is written for the page to show; see explain.
func (s *Server) savePackTarget(request *http.Request, paths savePaths) (identity [32]byte, directory, label string, err error) {
	game := request.URL.Query().Get(savePackQuery)
	if strings.TrimSpace(game) == "" {
		return identity, "", "", refuse("savepack.no-game")
	}
	archive, label, readErr := s.readGameArchive(game)
	if readErr != nil {
		return identity, "", "", refuse("savepack.game-missing")
	}
	summary, inspectErr := session.Inspect(archive)
	if inspectErr != nil {
		// A damaged archive still names its platform, but it cannot name the
		// directory its saves belong in, which is the whole of what is needed
		// here.
		return identity, "", "", refuse("savepack.unreadable-game")
	}
	s.migrateSaveOwner(summary, paths)
	directory = paths.saveDirectory(summary.Platform, summary.SaveOwner)
	// An owner the save tree cannot name is a different answer from a game
	// with no saves: the game has them and this server will not start it
	// for that reason, so saying it keeps none would be untrue.
	if directory == "" && summary.SaveOwner != "" {
		return identity, "", "", refuse("savepack.bad-owner", "owner", strconv.Quote(summary.SaveOwner))
	}
	if directory == "" {
		return identity, "", "", refuse("savepack.no-saves-kept")
	}
	return backend.SaveIdentity(archive), directory, label, nil
}

func (s *Server) exportSavePack(writer http.ResponseWriter, request *http.Request, paths savePaths) {
	identity, directory, label, err := s.savePackTarget(request, paths)
	if err != nil {
		writeError(writer, http.StatusBadRequest, s.explain(err))
		return
	}
	if request.URL.Path == "/api/savepack/recovery" {
		container, err := backend.NewDirectorySaveStore(directory).SaveRecovery(identity)
		if err != nil {
			writeError(writer, http.StatusInternalServerError, s.phrase("savepack.read-failed"))
			return
		}
		if container == nil {
			writeError(writer, http.StatusNotFound, s.phrase("savepack.no-recovery"))
			return
		}
		s.sendSavePack(writer, request, label+".previous", container)
		return
	}
	entries, err := backend.ReadSaveTree(directory)
	// An export takes no claim, so a directory that cannot hold the file lock
	// may be seen here first; see takeSaveClaimLocked.
	backend.WarnSaveLockFallback(s.logger, directory)
	if backend.SaveOverLimit(err) {
		writeError(writer, http.StatusRequestEntityTooLarge, s.phrase("savepack.tree-too-large"))
		return
	}
	if err != nil {
		s.logger.Error("could not read a save tree for export", "directory", directory, "error", err)
		writeError(writer, http.StatusInternalServerError, s.phrase("savepack.read-failed"))
		return
	}
	// An empty backup is worse than no backup: it is a file the person keeps,
	// believing their progress is in it. A game that has never saved is told
	// so instead.
	if len(entries) == 0 {
		writeError(writer, http.StatusNotFound, s.phrase("savepack.empty"))
		return
	}
	container, err := backend.EncodeSavePack(backend.SavePack{Identity: identity, Entries: entries})
	if err != nil {
		s.logger.Error("could not encode a save backup", "directory", directory, "error", err)
		writeError(writer, http.StatusInternalServerError, s.phrase("savepack.encode-failed"))
		return
	}

	s.logger.Info("a save was exported", "game", label, "entries", len(entries), "bytes", len(container))
	s.sendSavePack(writer, request, label, container)
}

func (s *Server) sendSavePack(writer http.ResponseWriter, request *http.Request, label string, container []byte) {
	securityHeaders(writer.Header())
	writer.Header().Set("Cache-Control", "no-store")
	writer.Header().Set("Content-Type", "application/octet-stream")
	writer.Header().Set("Content-Disposition", savePackDisposition(label))
	writer.Header().Set("Content-Length", fmt.Sprint(len(container)))
	if request.Method == http.MethodHead {
		writer.WriteHeader(http.StatusOK)
		return
	}
	writer.WriteHeader(http.StatusOK)
	if _, err := writer.Write(container); err != nil {
		s.logger.Warn("a save export did not finish sending", "game", label, "error", err)
	}
}

// savePackResult is what an import answers. The counts are there so the page
// can say what happened rather than only that it worked: a restore that wrote
// three entries and removed four is a different event from one that wrote
// three and removed none, and only the person looking at it knows whether that
// was what they wanted.
type savePackResult struct {
	Written  int  `json:"written"`
	Removed  int  `json:"removed"`
	Recovery bool `json:"recovery,omitempty"`
}

func (s *Server) importSavePack(writer http.ResponseWriter, request *http.Request, paths savePaths) {
	identity, directory, label, err := s.savePackTarget(request, paths)
	if err != nil {
		writeError(writer, http.StatusBadRequest, s.explain(err))
		return
	}
	body, err := readBody(request, maxSavePackUpload)
	if err != nil {
		if errors.Is(err, errBodyTooLarge) {
			writeError(writer, http.StatusRequestEntityTooLarge, s.phrase("savepack.too-large"))
			return
		}
		writeError(writer, http.StatusBadRequest, "Bad Request")
		return
	}

	pack, err := backend.DecodeSavePack(body)
	if err != nil {
		// Each of these is a different thing for the person holding the file to
		// do, which is why the container keeps them apart and why they are said
		// apart here.
		switch {
		case errors.Is(err, backend.ErrNotSavePack):
			writeError(writer, http.StatusBadRequest,
				s.phrase("savepack.not-a-backup", "extension", savePackExtension))
		case errors.Is(err, backend.ErrSavePackVersion):
			writeError(writer, http.StatusBadRequest, s.phrase("savepack.newer"))
		default:
			writeError(writer, http.StatusUnprocessableEntity, s.phrase("savepack.damaged"))
		}
		s.logger.Warn("refused a save import", "game", label, "reason", err)
		return
	}
	if pack.Identity != identity {
		// The bytes are fine and the file is somebody's real backup — of
		// another game. Saying that is the difference between looking for the
		// right file and looking for a second copy of this one.
		s.logger.Warn("refused a save import for another game", "game", label,
			"backup", shortIdentity(pack.Identity), "expected", shortIdentity(identity))
		writeError(writer, http.StatusConflict, s.phrase("savepack.other-game",
			"backup", shortIdentity(pack.Identity), "current", shortIdentity(identity)))
		return
	}
	// An export never writes an empty backup — a game that has not saved is
	// told so instead — so an empty one is not a backup this build made, and
	// restoring it would remove every save the game has and call that a
	// success.
	if len(pack.Entries) == 0 {
		s.logger.Warn("refused an empty save import", "game", label)
		writeError(writer, http.StatusUnprocessableEntity, s.phrase("savepack.backup-empty"))
		return
	}

	// A distinct preview endpoint is safe even when a cached page and the
	// running server disagree about the version of the import protocol.
	if request.URL.Path == "/api/savepack/preview" {
		plan, err := backend.PreviewSaveRestore(directory, pack)
		if err != nil {
			s.saveRestoreError(writer, err)
			return
		}
		result, err := json.Marshal(struct {
			backend.SaveRestorePlan
			Owner string `json:"owner"`
		}{plan, filepath.Base(directory)})
		if err != nil {
			writeError(writer, http.StatusInternalServerError, s.phrase("savepack.read-failed"))
			return
		}
		writeJSON(writer, http.StatusOK, result)
		return
	}
	// An import writes the tree whole, so it takes the same claim one save API
	// write takes, and for the same reason. Unlike that write it takes a parked
	// holder over — a person chose this file and this game, and the parked game
	// it would otherwise be refused by is this game.
	token := request.Header.Get("X-Save-Preview")
	claim := s.phrase("savepack.holder")
	held, holder := s.holdSaveDirectory(directory, claim, false)
	if !held && s.hasParkedSaveHolder(directory) {
		// Reject a stale confirmation before closing the parked game. Closing
		// can flush more saves, so RestoreSavePack checks once more under lock.
		plan, err := backend.PreviewSaveRestore(directory, pack)
		if err != nil {
			s.saveRestoreError(writer, err)
			return
		}
		if !plan.ConfirmedBy(token) {
			s.saveRestoreError(writer, backend.ErrSavePreviewChanged)
			return
		}
		held, holder = s.holdSaveDirectory(directory, claim, true)
	}
	if !held {
		s.logger.Warn("refused a save import into a directory a game holds",
			"game", label, "holder", holder)
		writeError(writer, http.StatusConflict, s.phrase("savepack.running", "holder", holder))
		return
	}
	defer s.releaseSaveDirectory(directory)

	written, removed, recovery, err := backend.RestoreSavePack(directory, pack, token)
	if err != nil {
		s.logger.Warn("save restore failed", "game", label, "written", written, "error", err)
		if recovery {
			writeError(writer, http.StatusInternalServerError, s.phrase("savepack.partial"))
			return
		}
		s.saveRestoreError(writer, err)
		return
	}
	s.logger.Info("a save was imported", "game", label, "written", written, "removed", removed)
	body, err = json.Marshal(savePackResult{Written: written, Removed: removed, Recovery: recovery})
	if err != nil {
		writeError(writer, http.StatusInternalServerError, "Internal Server Error")
		return
	}
	writeJSON(writer, http.StatusOK, body)
}

func (s *Server) saveRestoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, backend.ErrSavePreviewChanged):
		writeError(w, http.StatusConflict, s.phrase("savepack.changed"))
	case errors.Is(err, backend.ErrSaveBackupEmpty):
		writeError(w, http.StatusUnprocessableEntity, s.phrase("savepack.backup-empty"))
	case backend.SaveOverLimit(err):
		writeError(w, http.StatusRequestEntityTooLarge, s.phrase("savepack.tree-too-large"))
	default:
		writeError(w, http.StatusInternalServerError, s.phrase("savepack.restore-failed"))
	}
}

// shortIdentity is how an identity is shown to a person. The whole hash says
// nothing more than its first bytes do for the one question being asked — is
// this the same input — and a line of 64 hex characters in a message box is
// read by nobody.
func shortIdentity(identity [32]byte) string {
	return fmt.Sprintf("%x", identity[:4])
}

// savePackDisposition names the downloaded file. These names are Korean, and a
// Content-Disposition filename is Latin-1, so the name travels in the RFC 5987
// form every browser has read for a decade; the plain parameter carries a
// fallback for anything that does not.
func savePackDisposition(label string) string {
	name := label + savePackExtension
	return fmt.Sprintf(`attachment; filename="save%s"; filename*=UTF-8''%s`,
		savePackExtension, url.PathEscape(name))
}
