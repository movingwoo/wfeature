package backend

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"
)

// SaveStore persists guest save data across sessions. Keys are
// slash-separated printable names scoped by the platform that owns them —
// KTF uses "db/<name>", "jdb/<name>" and "fs/<path>", MIDP RMS uses
// "rms/<name>" — so one owner directory holds every kind of save a title
// writes without the platforms colliding.
type SaveStore interface {
	LoadSave(name string) ([]byte, bool)
	StoreSave(name string, data []byte) error
}

// ErrSaveDirectory reports a write whose destination is an existing directory.
var ErrSaveDirectory = errors.New("save destination is a directory")

// SaveReader distinguishes a missing entry from a failed read. Legacy stores
// remain usable through ReadSave, but cannot report errors they already hide.
type SaveReader interface {
	ReadSave(name string) ([]byte, bool, error)
}

// ReadSave uses the error-aware boundary when a store implements SaveReader.
func ReadSave(store SaveStore, name string) ([]byte, bool, error) {
	if store == nil {
		return nil, false, nil
	}
	if reader, ok := store.(SaveReader); ok {
		return reader.ReadSave(name)
	}
	data, exists := store.LoadSave(name)
	return data, exists, nil
}

// DirectorySaveStore persists save entries as files under one root
// directory, one file per key with key slashes as subdirectories and the case
// of each name spelled out (see save_names.go). Every Host opens one over the
// same layout, so the CLI and a browser session address the same entries.
type DirectorySaveStore struct {
	root string
}

// NewDirectorySaveStore roots a directory-backed save store. The directory
// is created on the first successful store.
func NewDirectorySaveStore(root string) *DirectorySaveStore {
	return &DirectorySaveStore{root: root}
}

// NormalizeSaveKey validates a save key and reduces it to the canonical form
// every Host stores under. Keys are slash-separated printable names. Empty and
// "." components are dropped rather than rejected — guests name databases the
// way they name files, and a guest can open "./OptionSave", which would
// otherwise never persist — while traversal components stay an error. Both
// Hosts normalize on the way in so a browser session and the CLI address the
// same entry, and so does the server save API.
func NormalizeSaveKey(name string) (string, error) {
	if name == "" || len(name) > 512 {
		return "", fmt.Errorf("save key %q length is invalid", name)
	}
	parts := make([]string, 0, strings.Count(name, "/")+1)
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			return "", fmt.Errorf("save key %q has an invalid component", name)
		}
		if strings.ContainsAny(part, "\\\x00") || strings.ContainsRune(part, os.PathSeparator) {
			return "", fmt.Errorf("save key %q has an invalid character", name)
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return "", fmt.Errorf("save key %q has no name", name)
	}
	return strings.Join(parts, "/"), nil
}

// LoadSave reads one persisted entry; a missing or unreadable file reports
// absence.
func (store *DirectorySaveStore) LoadSave(name string) ([]byte, bool) {
	data, exists, _ := store.ReadSave(name)
	return data, exists
}

// ReadSave reports absence for a missing file, a path below a non-directory and
// a path that is a directory, preserving other read errors.
func (store *DirectorySaveStore) ReadSave(name string) ([]byte, bool, error) {
	if store == nil {
		return nil, false, fmt.Errorf("save store has no root")
	}
	if _, err := NormalizeSaveKey(name); err != nil {
		return nil, false, err
	}
	unlock, err := lockSaveTree(store.root)
	if err != nil {
		return nil, false, err
	}
	defer unlock()
	if err := store.recoverSaveReplacement(); err != nil {
		return nil, false, err
	}
	names, err := store.settleSaveNames()
	if err != nil {
		return nil, false, err
	}
	return store.readSave(name, names)
}

func (store *DirectorySaveStore) readSave(name string, names saveNames) ([]byte, bool, error) {
	path, located, err := store.locateSave(name, names, false)
	if err != nil || !located {
		return nil, false, err
	}
	data, err := os.ReadFile(path)
	// Save keys form one overlay of the guest filesystem. A saved file may
	// share its name with an archive directory, so looking below that file
	// means this overlay has no entry; the archive can still supply one.
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil, false, nil
	}
	if err != nil {
		if keyIsDirectory(path) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return data, true, nil
}

// keyIsDirectory reports whether a key's path is a directory, which keys below
// it made: "fs/saves/slot" is stored as a file in a directory named "saves".
// Nothing was ever stored under "fs/saves" itself, since a write there fails,
// so a read of it has no entry. That is the answer the same read gave before
// the keys below it were written, and the one the memory store gives. A title
// that keeps its saves in a folder and asks whether the folder exists was told
// "no" on its first run and ended with a read error on every run after it.
//
// It is asked only after a read failed, so a read that succeeds costs nothing
// more, and it asks the path rather than matching the error: reading a
// directory is EISDIR on one system and a different error on another.
func keyIsDirectory(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// StoreSave writes one entry, creating the key's directories as needed.
//
// The write replaces the file rather than overwriting it: the bytes go to a
// temporary file beside the target, are flushed to the disk, and then take the
// name in one step. A save here is always written whole — the guest hands over
// the entire database every time it commits — so an overwrite that stops
// halfway, whether the machine lost power or the disk filled, leaves a file
// that is the front of the new save and the back of the old one. Nothing reads
// that as damaged: it is the game's own format, so the game loads it and the
// player finds their progress replaced by something that never existed. The
// rename is the one operation a file system will not do halfway, so what
// survives a failure is either the previous save or the new one.
func (store *DirectorySaveStore) StoreSave(name string, data []byte) error {
	if store == nil {
		return fmt.Errorf("save store has no root")
	}
	if _, err := NormalizeSaveKey(name); err != nil {
		return err
	}
	unlock, err := lockSaveTree(store.root)
	if err != nil {
		return err
	}
	defer unlock()
	if err := store.recoverSaveReplacement(); err != nil {
		return err
	}
	names, err := store.settleSaveNames()
	if err != nil {
		return err
	}
	return store.storeSave(name, data, &names)
}

func (store *DirectorySaveStore) storeSave(name string, data []byte, names *saveNames) error {
	path, err := store.prepareSaveWrite(name, names)
	if err != nil {
		return err
	}
	return writeSaveFile(path, data)
}

// prepareSaveWrite answers the path a key's entry is written at. A directory
// without the record becomes an encoded one before the first name with a '#'
// in it is written, and nothing is written to one that still holds an
// earlier build's names it could not convert, or a conversion it could not
// finish. A key whose encoded path is too
// long has no name to write unless an earlier build left it one, and is
// refused before the directory is touched (see saveNamesFit).
func (store *DirectorySaveStore) prepareSaveWrite(name string, names *saveNames) (string, error) {
	if store == nil || store.root == "" {
		return "", fmt.Errorf("save store has no root")
	}
	key, err := NormalizeSaveKey(name)
	if err != nil {
		return "", err
	}
	if names.refusesWrites() {
		return "", refuseSaveNamesWrite(store.root, *names)
	}
	if encoded := encodeSaveKey(key); names.naming == namingPlain && encoded != key && saveNamesFit(encoded) &&
		savePathFits(filepath.Join(store.root, filepath.FromSlash(encoded))) {
		if err := encodeSaveNames(store.root); err != nil {
			return "", fmt.Errorf("prepare save directory %s for the name %q: %w", store.root, key, err)
		}
		names.naming = namingEncoded
	}
	path, _, err := store.locateSave(key, *names, true)
	return path, err
}

// writeSaveFile replaces one file through a flushed temporary file beside it,
// creating its directory as needed. It is the write under every save, the
// record of how a directory's names read, and a checkpoint slot.
func writeSaveFile(path string, data []byte) error {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return err
	}
	// The temporary file is in the target's own directory, because a rename
	// is only atomic within one file system and a temporary directory
	// elsewhere may be on another one. The name is dotted so a listing of the
	// save tree passes over it, and carries the entry's own name so a leftover
	// from a killed process says which save it was.
	temporary, err := os.CreateTemp(directory, "."+temporaryPrefix(filepath.Base(path))+".*")
	if err != nil {
		return err
	}
	written := temporary.Name()
	// Every failure past this point removes the temporary file. The deferred
	// close is the same: closing twice reports an error that is not one.
	committed := false
	defer func() {
		if !committed {
			temporary.Close()
			os.Remove(written)
		}
	}()
	if _, err := temporary.Write(data); err != nil {
		return err
	}
	// The flush is what makes the rename mean anything: without it the name
	// can arrive on the disk before the bytes it points at, which is the
	// truncated save this is here to prevent.
	if err := temporary.Sync(); err != nil {
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	// CreateTemp makes the file readable by its owner alone; a save is the
	// user's data beside the rest of the tree, so it keeps the tree's mode.
	if err := os.Chmod(written, 0o644); err != nil {
		return err
	}
	if err := os.Rename(written, path); err != nil {
		if keyIsDirectory(path) {
			return fmt.Errorf("%w: %w", ErrSaveDirectory, err)
		}
		return err
	}
	committed = true
	syncDirectory(directory)
	return nil
}

// temporaryPrefix shortens an entry's name for the temporary file that will
// become it. A key may be longer than a file system's name limit on its own,
// and the decoration would then be what pushed a save that used to write over
// it. The cut is on a rune boundary: a name is bytes to the file system, but
// macOS refuses one that is not valid UTF-8.
func temporaryPrefix(name string) string {
	const limit = 64
	if len(name) <= limit {
		return name
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(name[cut]) {
		cut--
	}
	return name[:cut]
}

// syncDirectory flushes the directory entry the rename created, which is what
// makes the new name itself survive a power loss rather than only the bytes
// behind it. It is advisory: Windows has no directory handle to sync and
// answers with an error, and a file system that refuses says nothing about
// whether the save is safe, so a failure here is not the caller's to handle.
func syncDirectory(path string) {
	directory, err := os.Open(path)
	if err != nil {
		return
	}
	defer directory.Close()
	_ = directory.Sync()
}

// SaveRecordTombstone marks a deleted slot in an encoded record list. Record
// ids are handed to the guest and must not shift when a record is removed, so
// a deleted slot keeps its place instead of being compacted away.
const SaveRecordTombstone = 0xffffffff

// MaxSaveRecords bounds a decoded record list so a corrupt or hostile save
// cannot make the runtime allocate without limit.
const MaxSaveRecords = 1 << 20

// EncodeSaveRecords serializes a record list as a count followed by
// length-prefixed entries; nil records keep their slot with a tombstone.
func EncodeSaveRecords(records [][]byte) []byte {
	size := 4
	for _, record := range records {
		size += 4 + len(record)
	}
	encoded := make([]byte, 4, size)
	binary.LittleEndian.PutUint32(encoded, uint32(len(records)))
	for _, record := range records {
		var length [4]byte
		if record == nil {
			binary.LittleEndian.PutUint32(length[:], SaveRecordTombstone)
			encoded = append(encoded, length[:]...)
			continue
		}
		binary.LittleEndian.PutUint32(length[:], uint32(len(record)))
		encoded = append(encoded, length[:]...)
		encoded = append(encoded, record...)
	}
	return encoded
}

// DecodeSaveRecords reverses EncodeSaveRecords, rejecting truncated input. An
// empty record comes back empty and not nil: nil is a deleted record, and the
// encoding keeps the two apart.
func DecodeSaveRecords(encoded []byte) ([][]byte, error) {
	if len(encoded) < 4 {
		return nil, fmt.Errorf("save records header is truncated")
	}
	count := binary.LittleEndian.Uint32(encoded)
	if count > MaxSaveRecords {
		return nil, fmt.Errorf("save records count %d exceeds limit", count)
	}
	records := make([][]byte, 0, count)
	offset := 4
	for index := uint32(0); index < count; index++ {
		if offset+4 > len(encoded) {
			return nil, fmt.Errorf("save record %d length is truncated", index)
		}
		length := binary.LittleEndian.Uint32(encoded[offset:])
		offset += 4
		if length == SaveRecordTombstone {
			records = append(records, nil)
			continue
		}
		if uint64(offset)+uint64(length) > uint64(len(encoded)) {
			return nil, fmt.Errorf("save record %d data is truncated", index)
		}
		record := make([]byte, length)
		copy(record, encoded[offset:])
		records = append(records, record)
		offset += int(length)
	}
	if offset != len(encoded) {
		return nil, fmt.Errorf("save records have trailing data")
	}
	return records, nil
}
