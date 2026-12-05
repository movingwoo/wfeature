package backend

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
)

const (
	checkpointMagic = "WFSTATE\x00"
	// checkpointVersion names the records inside the envelope as well as its
	// layout. Version 3 keeps version 2's layout; it is the first whose
	// session and runtime records carry this build's audio, JVM heap and media
	// listener state, which a version 2 record lacks. A slot file is named
	// after it, so an earlier build's slot is refused for what it is.
	checkpointVersion            = 3
	compactCletCheckpointVersion = 4
	checkpointHeaderSize         = 88
	compactCletHeaderSize        = checkpointHeaderSize + sha256.Size
	checkpointSessionLimit       = 64 << 10
	checkpointRuntimeLimit       = 128 << 20
	// CheckpointLimit bounds an entire execution checkpoint before a Host reads
	// or accepts an uploaded file. A checkpoint carries no ordinary save, and
	// save backups have their own format.
	CheckpointLimit = compactCletHeaderSize + checkpointSessionLimit + checkpointRuntimeLimit

	CheckpointKTFJava   uint16 = 1
	CheckpointKTFModule uint16 = 2
	CheckpointKTFNative uint16 = 3
	// The LGT variants share one runtime; the number says which continuation
	// the record carries. A Clet is called and returns, so its record has no
	// parked guest call. An AOT Java title keeps guest threads parked inside
	// platform calls, and its record carries what each one still owes.
	CheckpointLGTClet   uint16 = 4
	CheckpointLGTJava   uint16 = 5
	CheckpointSKTJava   uint16 = 6
	CheckpointSKTScript uint16 = 7
	// CheckpointSKTClet is an SKT native WIPI-C program. Like an LGT Clet it
	// is called and returns, so its record has no parked guest call.
	CheckpointSKTClet   uint16 = 8
	CheckpointLGTEZJava uint16 = 9
)

var (
	ErrNotCheckpoint      = errors.New("backend: this is not an execution checkpoint")
	ErrCheckpointVersion  = errors.New("backend: this checkpoint version or execution variant is unsupported")
	ErrCheckpointDamaged  = errors.New("backend: this checkpoint is damaged or exceeds its limits")
	ErrCheckpointIdentity = errors.New("backend: this checkpoint belongs to a different archive")
)

// Checkpoint joins a shared session record and a platform execution record.
// It carries no ordinary save: a load restores execution state and leaves the
// game's saves where they are, so a slot holds nothing a load could put back.
// State codecs validate their own schemas; this envelope validates lengths,
// archive identity and transfer integrity. A checksum is not authentication.
// Every inner record remains untrusted.
type Checkpoint struct {
	Identity [32]byte
	Variant  uint16
	// CompactCletHeap isolates a resumed SKT heap with live blocks that
	// cannot be represented to a version 3 reader at their guest addresses.
	CompactCletHeap bool
	Session         []byte
	Runtime         []byte
}

func checkpointVariantSupported(variant uint16) bool {
	return variant >= CheckpointKTFJava && variant <= CheckpointLGTEZJava
}

// EncodeCheckpoint writes a profile-independent, little-endian
// envelope: magic(8), version(2), variant(2), archive SHA-256(32), two section
// lengths(4 each), a reserved word that is zero(4), SHA-256(32), then the
// session and runtime sections. The digest covers the first 56 header bytes
// and both sections. The reserved word is where version 1 kept the length of
// an embedded save generation. Version 4 inserts the digest of the paired
// version 3 slot at offset 88, before the two sections. The envelope digest
// also covers those 32 bytes.
func EncodeCheckpoint(saved Checkpoint) ([]byte, error) {
	if !checkpointVariantSupported(saved.Variant) || saved.CompactCletHeap && saved.Variant != CheckpointSKTClet {
		return nil, ErrCheckpointVersion
	}
	if len(saved.Session) > checkpointSessionLimit || len(saved.Runtime) > checkpointRuntimeLimit {
		return nil, ErrCheckpointDamaged
	}
	headerSize, version := checkpointHeaderSize, uint16(checkpointVersion)
	if saved.CompactCletHeap {
		headerSize, version = compactCletHeaderSize, compactCletCheckpointVersion
	}
	data := make([]byte, headerSize, headerSize+len(saved.Session)+len(saved.Runtime))
	copy(data, checkpointMagic)
	binary.LittleEndian.PutUint16(data[8:10], version)
	binary.LittleEndian.PutUint16(data[10:12], saved.Variant)
	copy(data[12:44], saved.Identity[:])
	binary.LittleEndian.PutUint32(data[44:48], uint32(len(saved.Session)))
	binary.LittleEndian.PutUint32(data[48:52], uint32(len(saved.Runtime)))
	data = append(data, saved.Session...)
	data = append(data, saved.Runtime...)
	copy(data[56:88], checkpointDigest(data))
	return data, nil
}

func checkpointDigest(data []byte) []byte {
	hash := sha256.New()
	_, _ = hash.Write(data[:56])
	_, _ = hash.Write(data[checkpointHeaderSize:])
	return hash.Sum(nil)
}

// DecodeCheckpoint checks the expected archive before allocating section
// copies. Returned sections do not alias the input buffer.
//
// The version is read before the size is bounded, so an envelope of an earlier
// format answers ErrCheckpointVersion whatever its size: an earlier format
// could be larger than this one's limit, and "damaged" would be the wrong
// thing to tell its owner.
func DecodeCheckpoint(data []byte, identity [32]byte) (Checkpoint, error) {
	saved, err := checkpointEnvelope(data, identity)
	if err != nil {
		return Checkpoint{}, err
	}
	saved.Session, saved.Runtime = bytes.Clone(saved.Session), bytes.Clone(saved.Runtime)
	return saved, nil
}

// checkpointEnvelope validates the on-disk bytes. Its sections alias data.
func checkpointEnvelope(data []byte, identity [32]byte) (Checkpoint, error) {
	if len(data) < 8 || string(data[:8]) != checkpointMagic {
		return Checkpoint{}, ErrNotCheckpoint
	}
	if len(data) < checkpointHeaderSize {
		return Checkpoint{}, ErrCheckpointDamaged
	}
	variant := binary.LittleEndian.Uint16(data[10:12])
	version := binary.LittleEndian.Uint16(data[8:10])
	compact := version == compactCletCheckpointVersion && variant == CheckpointSKTClet
	if !checkpointVariantSupported(variant) || (version != checkpointVersion && !compact) {
		return Checkpoint{}, ErrCheckpointVersion
	}
	headerSize := checkpointHeaderSize
	if compact {
		headerSize = compactCletHeaderSize
	}
	if len(data) < headerSize || len(data) > CheckpointLimit {
		return Checkpoint{}, ErrCheckpointDamaged
	}
	sessionSize := uint64(binary.LittleEndian.Uint32(data[44:48]))
	runtimeSize := uint64(binary.LittleEndian.Uint32(data[48:52]))
	if binary.LittleEndian.Uint32(data[52:56]) != 0 || sessionSize > checkpointSessionLimit || runtimeSize > checkpointRuntimeLimit ||
		sessionSize+runtimeSize != uint64(len(data)-headerSize) || !bytes.Equal(data[56:88], checkpointDigest(data)) {
		return Checkpoint{}, ErrCheckpointDamaged
	}
	if !bytes.Equal(data[12:44], identity[:]) {
		return Checkpoint{}, ErrCheckpointIdentity
	}
	runtimeStart := headerSize + int(sessionSize)
	return Checkpoint{Identity: identity, Variant: variant, CompactCletHeap: compact, Session: data[headerSize:runtimeStart], Runtime: data[runtimeStart:]}, nil
}
