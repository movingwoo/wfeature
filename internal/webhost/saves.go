package webhost

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/movingwoo/wfeature/internal/accounts"
	"github.com/movingwoo/wfeature/internal/backend"
)

// platforms are the save trees a request may name. The platform-less form
// means KTF, which is the contract the page used before the other platforms
// existed and which a stored URL still uses.
var platforms = map[string]bool{"ktf": true, "lgt": true, "skt": true}

// ownerRejected reports whether an owner directory name carries something that
// could steer a path. An owner is a name the Host chose — a PID for KTF and
// LGT, the MIDlet-Name for SKT — and those carry spaces and Korean,
// so the rule is what a name must not contain rather than a list of what it
// may. The Windows-illegal set is refused too, so one save tree copied between
// machines still resolves.
func ownerRejected(owner string) bool {
	return backend.SaveOwnerRefused(owner)
}

// savePaths names the configured KTF directory. Other platforms use its siblings.
type savePaths string

func sharedSavePaths(root string) (savePaths, error) {
	if root == "" {
		root = SaveRootIn("var")
	}
	base, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	if filepath.Dir(base) == base {
		return "", errors.New("shared save trees need a directory below the volume root")
	}
	return savePaths(base), nil
}

// SharedSaveRoots identifies the personal save trees and the separate base
// for per-account storage. The explicit personal KTF URL also has a tree.
func SharedSaveRoots(root string) (personal []string, users string, err error) {
	base, err := sharedSavePaths(root)
	if err != nil {
		return nil, "", err
	}
	personal = []string{string(base)}
	for platform := range platforms {
		personal = append(personal, filepath.Join(filepath.Dir(string(base)), platform))
	}
	return personal, base.usersRoot(), nil
}

func (s *Server) pathsFor(user accounts.User) savePaths {
	if user.ID == "" || user.Legacy {
		return s.savePaths
	}
	return savePaths(filepath.Join(s.savePaths.usersRoot(), user.ID, filepath.Base(string(s.savePaths))))
}

func (paths savePaths) usersRoot() string {
	base := filepath.Clean(string(paths))
	users := "users"
	// A custom KTF directory can itself be called users. Keep the account
	// trees beside it so binding that personal directory never exposes them.
	if strings.EqualFold(filepath.Base(base), users) {
		users = ".wfeature-users"
	}
	return filepath.Join(filepath.Dir(base), users)
}

func (paths savePaths) prepareUsersRoot() error {
	if runtime.GOOS == "windows" {
		return nil
	}
	users := paths.usersRoot()
	// The parent also holds personal saves and keeps their usual permissions.
	if err := os.MkdirAll(filepath.Dir(users), 0755); err != nil {
		return err
	}
	if err := os.MkdirAll(users, 0700); err != nil {
		return err
	}
	dir, err := os.OpenRoot(users)
	if err != nil {
		return err
	}
	defer dir.Close()
	info, err := dir.Stat(".")
	if err != nil || info.Mode().Perm()&0077 == 0 {
		return err
	}
	// Older servers created this directory with ordinary save permissions.
	if err := dir.Chmod(".", info.Mode()&^0077); err != nil {
		return err
	}
	info, err = dir.Stat(".")
	if err != nil {
		return err
	}
	if info.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("filesystem did not apply owner-only permissions to %q", users)
	}
	return nil
}

// saveResponse is the shape the page reads: every entry of one owner, keyed by
// the same slash-separated save keys the DirectorySaveStore stores them under.
// A key is not the name on disk, which spells its case out (see
// backend/save_names.go).
type saveResponse struct {
	Saves map[string]string `json:"saves"`
}

// serveSaves answers the save API, where <owner> is the game's PID for KTF and
// LGT and its MIDlet-Name for SKT:
//
//	GET /api/saves/<owner>                  -> { saves: { key: base64 } }
//	PUT /api/saves/<owner>/<key>            <- the raw body persists one entry
//	GET /api/saves/<platform>/<owner>       -> the same, on another platform
//	PUT /api/saves/<platform>/<owner>/<key>
func (s *Server) serveSaves(writer http.ResponseWriter, request *http.Request, paths savePaths) {
	segments, err := pathComponents(strings.TrimPrefix(request.URL.Path, "/api/saves"))
	if err != nil || len(segments) == 0 {
		writeError(writer, http.StatusBadRequest, "Bad Request")
		return
	}

	root := string(paths)
	if len(segments) > 1 && platforms[segments[0]] {
		// A platform segment reroots the request; the tree keeps its profile
		// and swaps only the platform directory.
		if s.accounts == nil {
			root = filepath.Join(filepath.Dir(root), segments[0])
		} else {
			root = paths.platformSaveRoot(segments[0])
		}
		segments = segments[1:]
	}
	owner := segments[0]
	if ownerRejected(owner) {
		writeError(writer, http.StatusBadRequest, "Bad Request")
		return
	}
	ownerRoot := filepath.Join(root, owner)

	switch {
	case request.Method == http.MethodGet && len(segments) == 1:
		s.listSaves(writer, ownerRoot)
	case request.Method == http.MethodPut && len(segments) > 1:
		s.storeSave(writer, request, ownerRoot, strings.Join(segments[1:], "/"))
	default:
		writeError(writer, http.StatusMethodNotAllowed, "Method Not Allowed")
	}
}

func (s *Server) listSaves(writer http.ResponseWriter, ownerRoot string) {
	saves := map[string]string{}
	// A game with no saves yet is the normal first run, so a missing
	// directory is an empty answer rather than a 404 the page has to handle,
	// which is what ReadSaveTree answers for a directory that is not there.
	//
	// This used to walk the tree here and skip every dotted name, on the
	// reasoning that a dotted file is one a killed process left behind on its
	// way to a rename. Half of that is right, and the half that is wrong loses
	// data: every platform keeps load-bearing state under a dotted name —
	// MIDP's `rms/.index` is what says a record store exists at all
	// (docs/rms.md), and the file layers keep `.removed`, `.created` and
	// `.dirs` — so this answered with a save whose stores the reader cannot
	// find. ReadSaveTree skips the temporary shape specifically instead; see
	// backend/savepack.go.
	entries, err := backend.ReadSaveTree(ownerRoot)
	// A listing takes no claim, so a directory that cannot hold the file lock
	// may be seen here first; see takeSaveClaimLocked.
	backend.WarnSaveLockFallback(s.logger, ownerRoot)
	if backend.SaveOverLimit(err) {
		writeError(writer, http.StatusRequestEntityTooLarge, s.phrase("savepack.tree-too-large"))
		return
	}
	if err != nil {
		s.logger.Warn("save directory unreadable", "path", ownerRoot, "error", err)
		writeError(writer, http.StatusInternalServerError, s.phrase("savepack.read-failed"))
		return
	}
	for _, entry := range entries {
		saves[entry.Key] = base64.StdEncoding.EncodeToString(entry.Data)
	}
	body, err := json.Marshal(saveResponse{Saves: saves})
	if err != nil {
		writeError(writer, http.StatusInternalServerError, "Internal Server Error")
		return
	}
	writeJSON(writer, http.StatusOK, body)
}

func (s *Server) storeSave(writer http.ResponseWriter, request *http.Request, ownerRoot, rawKey string) {
	// Both Hosts normalize on the way in, so a browser session and the CLI
	// address the same entry: a guest that opens "./OptionSave" persists to
	// the same file either way.
	key, err := backend.NormalizeSaveKey(rawKey)
	if err != nil {
		writeError(writer, http.StatusBadRequest, "Bad Request")
		return
	}
	body, err := readBody(request, maxRequestBody)
	if err != nil {
		writeError(writer, http.StatusBadRequest, "Bad Request")
		return
	}
	// One game's saves belong to one writer. A session reads the files when
	// the guest asks and writes them back whole, so an entry put here under a
	// running game is gone at that game's next commit with nothing reported
	// anywhere — which is the same defect the sessions arbitrate among
	// themselves, arriving by the other road. See saveclaim.go.
	held, holder := s.holdSaveDirectory(ownerRoot, "the save API", false)
	if !held {
		s.logger.Warn("refused a save write into a directory a game holds",
			"owner", filepath.Base(ownerRoot), "key", key, "game", holder)
		writeError(writer, http.StatusConflict, "the game holding these saves is open: "+holder)
		return
	}
	defer s.releaseSaveDirectory(ownerRoot)
	if err := backend.NewDirectorySaveStore(ownerRoot).StoreSave(key, body); err != nil {
		s.logger.Error("save could not be written", "owner", filepath.Base(ownerRoot), "key", key, "error", err)
		writeError(writer, http.StatusInternalServerError, "Internal Server Error")
		return
	}
	securityHeaders(writer.Header())
	writer.Header().Set("Cache-Control", "no-store")
	writer.WriteHeader(http.StatusNoContent)
}

// errBodyTooLarge is the one reason a body is refused that a caller may want
// to put into different words: it is the only one with a fix the person on the
// other end can carry out.
var errBodyTooLarge = errors.New("webhost: the request body is over the limit")

// readBody reads a request body up to a limit and refuses anything longer,
// rather than truncating it into a save the game would later fail to read.
func readBody(request *http.Request, limit int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(request.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, errBodyTooLarge
	}
	return body, nil
}
