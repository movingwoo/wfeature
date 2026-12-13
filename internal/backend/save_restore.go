package backend

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
)

// SaveRestorePlan compares logical keys. The counts cover the whole tree.
// The page only needs a few examples, even at the snapshot entry limit.
type SaveRestorePlan struct {
	Token         string   `json:"token"`
	Removed       int      `json:"removed"`
	Overwritten   int      `json:"overwritten"`
	RemoveKeys    []string `json:"remove_keys,omitempty"`
	OverwriteKeys []string `json:"overwrite_keys,omitempty"`
}

var ErrSavePreviewChanged = errors.New("save restore needs a current preview")

func (p SaveRestorePlan) replacesFiles() bool {
	return p.Overwritten != 0 || p.Removed != 0
}

// ConfirmedBy also accepts an older client's tokenless import when it can
// only add files. An explicit token must always match the current tree.
func (p SaveRestorePlan) ConfirmedBy(token string) bool {
	if token == "" {
		return !p.replacesFiles()
	}
	return token == p.Token
}

func compareSaveTrees(root string, identity [32]byte, current, incoming []SaveEntry) SaveRestorePlan {
	const examples = 3
	h := sha256.New()
	h.Write(identity[:])
	// Include both sets of keys and bytes. A second writer can change a file
	// without changing its size or any of the displayed counts.
	part := func(b []byte) {
		var length [8]byte
		binary.BigEndian.PutUint64(length[:], uint64(len(b)))
		h.Write(length[:])
		h.Write(b)
	}
	part([]byte(root))
	for _, entries := range [][]SaveEntry{current, incoming} {
		for _, e := range entries {
			part([]byte(e.Key))
			part(e.Data)
		}
		part(nil) // No valid key is empty.
	}
	p := SaveRestorePlan{Token: fmt.Sprintf("%x", h.Sum(nil))}
	byKey := make(map[string][]byte, len(incoming))
	for _, e := range incoming {
		byKey[e.Key] = e.Data
	}
	for _, old := range current {
		if data, ok := byKey[old.Key]; !ok {
			p.Removed++
			if len(p.RemoveKeys) < examples {
				p.RemoveKeys = append(p.RemoveKeys, old.Key)
			}
		} else if !bytes.Equal(old.Data, data) {
			p.Overwritten++
			if len(p.OverwriteKeys) < examples {
				p.OverwriteKeys = append(p.OverwriteKeys, old.Key)
			}
		}
	}
	return p
}

func PreviewSaveRestore(root string, pack SavePack) (SaveRestorePlan, error) {
	incoming, err := restoreEntries(pack.Entries)
	if err != nil {
		return SaveRestorePlan{}, err
	}
	if len(incoming) == 0 {
		return SaveRestorePlan{}, ErrSaveBackupEmpty
	}
	current, err := ReadSaveTree(root)
	if err != nil {
		return SaveRestorePlan{}, err
	}
	return compareSaveTrees(root, pack.Identity, current, incoming), nil
}

// RestoreSavePack requires a matching preview before removing or overwriting
// any key. A caller supplying a token always gets a stale-state check, even
// if a concurrent writer has since emptied the directory.
func RestoreSavePack(root string, pack SavePack, token string) (written, removed int, recovery bool, err error) {
	if root == "" {
		return 0, 0, false, errors.New("backend: the save tree has no root")
	}
	incoming, err := restoreEntries(pack.Entries)
	if err != nil {
		return 0, 0, false, err
	}
	if len(incoming) == 0 {
		return 0, 0, false, ErrSaveBackupEmpty
	}
	unlock, err := lockSaveTree(root)
	if err != nil {
		return 0, 0, false, err
	}
	defer unlock()
	current, err := readSaveTreeLocked(root, maxSnapshotSaveEntries, savePackLimit)
	if err != nil {
		return 0, 0, false, err
	}
	plan := compareSaveTrees(root, pack.Identity, current, incoming)
	if !plan.ConfirmedBy(token) {
		return 0, 0, false, ErrSavePreviewChanged
	}
	var prepare func() error
	if plan.replacesFiles() {
		prepare = func() error {
			data, err := EncodeSavePack(SavePack{Identity: pack.Identity, Entries: current})
			if err != nil {
				return err
			}
			// Keep one generation per archive outside guest storage. An export,
			// a quick load or a restore for a sibling archive cannot consume it.
			path, _, err := NewDirectorySaveStore(root).checkpointDirectory(true)
			if err != nil {
				return err
			}
			target := filepath.Join(path, recoveryName(pack.Identity))
			if _, err := regularSlotExists(target); err != nil {
				return err
			}
			if err := writeSaveFile(target, data); err != nil {
				return err
			}
			syncDirectory(path)
			recovery = true
			return nil
		}
	}
	written, removed, err = writeSaveTreeLocked(root, incoming, prepare)
	return written, removed, recovery, err
}

func recoveryName(id [32]byte) string { return fmt.Sprintf("%x.restore.wfs", id) }

// SaveRecovery returns the last pre-import backup for this exact archive.
func (store *DirectorySaveStore) SaveRecovery(id [32]byte) ([]byte, error) {
	dir, done, err := store.openCheckpointDirectory()
	if err != nil || dir == nil {
		return nil, err
	}
	defer done()
	name := recoveryName(id)
	info, err := dir.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	const limit = MaxSavePackSize
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New("invalid save recovery file")
	}
	f, err := dir.Open(name)
	if err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(io.LimitReader(f, limit+1))
	if err = errors.Join(readErr, f.Close()); err != nil {
		return nil, err
	}
	pack, err := DecodeSavePack(data)
	if err != nil || pack.Identity != id {
		return nil, errors.New("invalid save recovery backup")
	}
	return data, nil
}
