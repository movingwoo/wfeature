package backend

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// One small Host image per archive beside the slots, outside ordinary saves.
// The envelope digest is the first 32 bytes. A crash between the two renames
// or a save by a different build cannot pair old pixels with a different slot.
// The next eight bytes hold the original slot modification time in Unix
// nanoseconds, so copying a slot does not change the displayed save time.
const (
	checkpointPreviewLimit = 128 << 10
	previewHeaderSize      = sha256.Size + 8
)

type CheckpointPreview struct {
	SavedAt time.Time
	Image   []byte
}

func previewName(identity [32]byte) string {
	return fmt.Sprintf("%x.preview", identity)
}

func storeCheckpointPreview(target string, identity [32]byte, digest, image []byte) {
	path := filepath.Join(filepath.Dir(target), previewName(identity))
	exists, err := regularSlotExists(path)
	if err != nil {
		return
	}
	if len(image) == 0 || len(image) > checkpointPreviewLimit {
		if exists {
			_ = os.Remove(path)
		}
		return
	}
	info, err := os.Stat(target)
	if err != nil {
		return
	}
	data := make([]byte, previewHeaderSize, previewHeaderSize+len(image))
	copy(data, digest)
	binary.LittleEndian.PutUint64(data[sha256.Size:], uint64(info.ModTime().UnixNano()))
	_ = writeSaveFile(path, append(data, image...))
}

// CheckpointPreview reads the slot time even for a save predating thumbnails.
// Reading a header does not establish that the game can load the slot.
func (store *DirectorySaveStore) CheckpointPreview(identity [32]byte) (CheckpointPreview, bool, error) {
	directory, done, err := store.openCheckpointDirectory()
	if err != nil || directory == nil {
		return CheckpointPreview{}, false, err
	}
	defer done()
	name, found, err := currentCheckpointSlot(directory, identity)
	if err != nil {
		return CheckpointPreview{}, false, err
	}
	var digest []byte
	if !found {
		name, found, err = legacyCheckpointSlot(directory, identity)
		if err != nil || !found {
			return CheckpointPreview{}, false, err
		}
	} else {
		size := checkpointHeaderSize
		if name == compactCletSlotName(identity) {
			size = compactCletHeaderSize
		}
		header, err := readPreviewFile(directory, name, size)
		if err != nil {
			return CheckpointPreview{}, false, err
		}
		if size == compactCletHeaderSize {
			rollback, err := newerRollbackSlot(directory, identity, header[checkpointHeaderSize:])
			if err != nil {
				return CheckpointPreview{}, false, err
			}
			if rollback != nil {
				name = checkpointSlotName(identity)
				header = rollback[:checkpointHeaderSize]
			}
		}
		digest = header[56:88]
	}
	info, err := directory.Lstat(name)
	if err != nil {
		return CheckpointPreview{}, false, err
	}
	preview := CheckpointPreview{SavedAt: info.ModTime().UTC()}
	if digest != nil {
		file := previewName(identity)
		if side, err := directory.Lstat(file); err == nil && side.Mode().IsRegular() &&
			side.Size() > previewHeaderSize && side.Size() <= previewHeaderSize+checkpointPreviewLimit {
			data, err := readPreviewFile(directory, file, int(side.Size()))
			if err == nil && bytes.Equal(digest, data[:sha256.Size]) {
				preview.SavedAt = time.Unix(0, int64(binary.LittleEndian.Uint64(data[sha256.Size:]))).UTC()
				preview.Image = data[previewHeaderSize:]
			}
		}
	}
	return preview, true, nil
}

// Callers check regular files and bound the count before opening.
func readPreviewFile(directory *os.Root, name string, count int) ([]byte, error) {
	file, err := directory.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data := make([]byte, count)
	_, err = io.ReadFull(file, data)
	return data, err
}
