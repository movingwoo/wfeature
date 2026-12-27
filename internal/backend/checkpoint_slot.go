package backend

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// Checkpoint slots are Host files beside the owner directory, never SaveStore
// keys. The active slot belongs to the exact archive and stays out of save exports.
// Hosts retain their directory claim while capturing and writing a slot or
// while loading and adopting one.
//
// The file name carries the envelope version. A version 1 or version 2 slot
// keeps its earlier name and is never written, renamed or removed here:
// it is reported as present, refused when it is loaded, and left for its owner.
// A new quick save is written beside it under the current name, so no build
// overwrites another format's slot.
//
// The owner directory may be a link to saves kept elsewhere. A slot is a file
// in the reserved directory beside the link, named after it, and a quick save
// or a quick load reaches the saves themselves only through ordinary reads and
// writes, which follow the link; nothing here renames or stages the owner
// directory. So a linked root is followed like any other. The reserved
// directories themselves must still be real directories.
func (store *DirectorySaveStore) checkpointDirectory(create bool) (string, bool, error) {
	paths, err := replacementPaths(store.root)
	if err != nil {
		return "", false, err
	}
	if _, err := ownerSaveDirectory(paths.root); err != nil {
		return "", false, err
	}
	if create {
		if err := prepareSaveDirectory(paths); err != nil {
			return "", false, err
		}
	}
	for _, directory := range []string{filepath.Dir(paths.directory), paths.directory} {
		if create {
			if err := os.Mkdir(directory, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
				return "", false, err
			}
		}
		exists, err := existingSaveDirectory(directory)
		if err != nil || !exists {
			return "", false, err
		}
	}
	return paths.directory, true, nil
}

func checkpointSlotName(identity [32]byte) string {
	return fmt.Sprintf("%x.v%d.wfq", identity, checkpointVersion)
}

func compactCletSlotName(identity [32]byte) string {
	return fmt.Sprintf("%x.v%d.wfq", identity, compactCletCheckpointVersion)
}

// legacyCheckpointSlotNames are the names earlier envelope versions were stored
// under, newest first: version 2, which 0.5.2 wrote, and version 1.
func legacyCheckpointSlotNames(identity [32]byte) []string {
	return []string{fmt.Sprintf("%x.v2.wfq", identity), fmt.Sprintf("%x.wfq", identity)}
}

// A version 4 capture becomes active without replacing the version 3 file
// that a rollback can still read. The next compatible capture switches back.
func currentCheckpointSlot(directory *os.Root, identity [32]byte) (string, bool, error) {
	for _, name := range []string{compactCletSlotName(identity), checkpointSlotName(identity)} {
		info, err := directory.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", false, err
		}
		if !info.Mode().IsRegular() || info.Size() < checkpointHeaderSize || info.Size() > CheckpointLimit {
			return "", false, fmt.Errorf("checkpoint slot is not a regular file within size limits")
		}
		return name, true, nil
	}
	return "", false, nil
}

// legacyCheckpointSlot names the newest regular file under an earlier name. Its
// size is not judged and its bytes are not read: an earlier format had its own
// limits, and nothing here will decode it.
func legacyCheckpointSlot(directory *os.Root, identity [32]byte) (string, bool, error) {
	for _, name := range legacyCheckpointSlotNames(identity) {
		info, err := directory.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", false, err
		}
		if info.Mode().IsRegular() {
			return name, true, nil
		}
	}
	return "", false, nil
}

func legacyCheckpointSlotInfo(directory *os.Root, identity [32]byte) (bool, error) {
	_, found, err := legacyCheckpointSlot(directory, identity)
	return found, err
}

// openCheckpointDirectory takes the tree lock, settles an interrupted
// replacement and opens the reserved directory if it exists. The caller closes
// the root and releases the lock through the returned function.
func (store *DirectorySaveStore) openCheckpointDirectory() (*os.Root, func(), error) {
	if store == nil {
		return nil, nil, fmt.Errorf("checkpoint store has no root")
	}
	unlock, err := lockSaveTree(store.root)
	if err != nil {
		return nil, nil, err
	}
	if err := store.recoverSaveReplacement(); err != nil {
		unlock()
		return nil, nil, err
	}
	path, exists, err := store.checkpointDirectory(false)
	if err != nil || !exists {
		unlock()
		return nil, nil, err
	}
	directory, err := os.OpenRoot(path)
	if err != nil {
		unlock()
		return nil, nil, err
	}
	return directory, func() {
		_ = directory.Close()
		unlock()
	}, nil
}

// HasCheckpoint checks slot presence and file bounds without reading a large
// checkpoint. Load and detached restoration still validate the actual bytes.
// A slot in an earlier format counts as present, so that a Host offers the
// load and the person who asks for it is told why it is refused.
func (store *DirectorySaveStore) HasCheckpoint(identity [32]byte) (bool, error) {
	directory, done, err := store.openCheckpointDirectory()
	if err != nil || directory == nil {
		return false, err
	}
	defer done()
	if _, exists, err := currentCheckpointSlot(directory, identity); err != nil || exists {
		return exists, err
	}
	return legacyCheckpointSlotInfo(directory, identity)
}

// LegacyCheckpoint reports whether a slot in an earlier format is still beside
// the saves. It is only asked whether the file exists.
func (store *DirectorySaveStore) LegacyCheckpoint(identity [32]byte) (bool, error) {
	directory, done, err := store.openCheckpointDirectory()
	if err != nil || directory == nil {
		return false, err
	}
	defer done()
	return legacyCheckpointSlotInfo(directory, identity)
}

// LoadCheckpoint bounds the read even if a file grows after Stat. The shared
// session checks identity, integrity and all state records before adoption.
// With only an earlier-format slot it answers found with ErrCheckpointLegacy
// and reads nothing: the file is left exactly as it is.
func (store *DirectorySaveStore) LoadCheckpoint(identity [32]byte) ([]byte, bool, error) {
	directory, done, err := store.openCheckpointDirectory()
	if err != nil || directory == nil {
		return nil, false, err
	}
	defer done()
	name, exists, err := currentCheckpointSlot(directory, identity)
	if err != nil {
		return nil, false, err
	}
	if !exists {
		name, legacy, err := legacyCheckpointSlot(directory, identity)
		if err != nil || !legacy {
			return nil, false, err
		}
		return nil, true, fmt.Errorf("%w: %s was left in place", ErrCheckpointLegacy, name)
	}
	data, err := readCheckpointSlot(directory, name)
	if err != nil {
		return nil, false, err
	}
	if name == compactCletSlotName(identity) {
		// Validate the compact record before using the rollback digest it
		// carries. An older executable can replace only the version 3 slot.
		saved, err := checkpointEnvelope(data, identity)
		if err != nil {
			return nil, false, err
		}
		if !saved.CompactCletHeap {
			return nil, false, ErrCheckpointDamaged
		}
		rollback, err := newerRollbackSlot(directory, identity, data[checkpointHeaderSize:compactCletHeaderSize])
		if err != nil {
			return nil, false, err
		}
		if rollback != nil {
			data = rollback
		}
	}
	return data, true, nil
}

// Preview and restore must agree on which slot an older binary replaced.
func newerRollbackSlot(directory *os.Root, identity [32]byte, paired []byte) ([]byte, error) {
	digest, found, err := rollbackSlotDigest(directory, identity)
	if err != nil || !found || bytes.Equal(digest[:], paired) {
		return nil, err
	}
	rollback, err := readCheckpointSlot(directory, checkpointSlotName(identity))
	if err != nil {
		return nil, err
	}
	// Only a valid replacement can supersede the intact compact capture.
	if candidate, err := checkpointEnvelope(rollback, identity); err == nil && candidate.Variant == CheckpointSKTClet && !candidate.CompactCletHeap {
		return rollback, nil
	}
	return nil, nil
}

func readCheckpointSlot(directory *os.Root, name string) ([]byte, error) {
	file, err := directory.Open(name)
	if err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(io.LimitReader(file, CheckpointLimit+1))
	if err := errors.Join(readErr, file.Close()); err != nil {
		return nil, err
	}
	if len(data) > CheckpointLimit {
		return nil, ErrCheckpointDamaged
	}
	return data, nil
}

// rollbackSlotDigest identifies the version 3 checkpoint that an older build
// can replace. File times can coincide across saves. Only a regular file with
// the expected archive and version can select that timeline over a compact one.
func rollbackSlotDigest(directory *os.Root, identity [32]byte) ([sha256.Size]byte, bool, error) {
	var digest [sha256.Size]byte
	name := checkpointSlotName(identity)
	info, err := directory.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return digest, false, nil
	}
	if err != nil {
		return digest, false, err
	}
	if !info.Mode().IsRegular() || info.Size() < checkpointHeaderSize || info.Size() > CheckpointLimit {
		return digest, false, nil
	}
	file, err := directory.Open(name)
	if err != nil {
		return digest, false, err
	}
	var header [checkpointHeaderSize]byte
	_, readErr := io.ReadFull(file, header[:])
	if err := errors.Join(readErr, file.Close()); err != nil {
		return digest, false, err
	}
	if string(header[:8]) != checkpointMagic || binary.LittleEndian.Uint16(header[8:10]) != checkpointVersion ||
		binary.LittleEndian.Uint16(header[10:12]) != CheckpointSKTClet || !bytes.Equal(header[12:44], identity[:]) {
		return digest, false, nil
	}
	copy(digest[:], header[56:88])
	return digest, true, nil
}

// StoreCheckpoint checks the envelope before replacing the previous slot using
// the ordinary synced temporary-file write. It never writes guest save keys,
// and preserves the previous version 3 slot when a compact Clet needs version 4.
func (store *DirectorySaveStore) StoreCheckpoint(identity [32]byte, data []byte) error {
	return store.StoreCheckpointWithPreview(identity, data, nil)
}

// StoreCheckpointWithPreview commits the slot first. A missing or unwritable
// thumbnail must never prevent a save or turn a committed save into a refusal.
func (store *DirectorySaveStore) StoreCheckpointWithPreview(identity [32]byte, data, preview []byte) error {
	if store == nil {
		return fmt.Errorf("checkpoint store has no root")
	}
	checkpoint, err := checkpointEnvelope(data, identity)
	if err != nil {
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
	path, _, err := store.checkpointDirectory(true)
	if err != nil {
		return err
	}
	compactPath := filepath.Join(path, compactCletSlotName(identity))
	hasCompact, err := regularSlotExists(compactPath)
	if err != nil {
		return err
	}
	target := compactPath
	if checkpoint.CompactCletHeap {
		directory, err := os.OpenRoot(path)
		if err != nil {
			return err
		}
		digest, _, readErr := rollbackSlotDigest(directory, identity)
		if err := errors.Join(readErr, directory.Close()); err != nil {
			return err
		}
		data = bytes.Clone(data)
		copy(data[checkpointHeaderSize:compactCletHeaderSize], digest[:])
		copy(data[56:88], checkpointDigest(data))
	} else {
		target = filepath.Join(path, checkpointSlotName(identity))
		if _, err := regularSlotExists(target); err != nil {
			return err
		}
	}
	if err := writeSaveFile(target, data); err != nil {
		return err
	}
	if hasCompact && !checkpoint.CompactCletHeap {
		// Retire the superseded compact slot only after the compatible file
		// has been synced and renamed under the same lock.
		if err := os.Remove(compactPath); err != nil {
			return err
		}
		syncDirectory(path)
	}
	storeCheckpointPreview(target, identity, data[56:88], preview)
	syncDirectory(filepath.Dir(path))
	syncDirectory(filepath.Dir(filepath.Dir(path)))
	return nil
}

func regularSlotExists(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("checkpoint slot is not a regular file")
	}
	return true, nil
}
