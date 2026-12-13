// Package lgt runs LGT (LG Telecom) handset games. An LGT title ships its
// code as a standard ARM ELF executable rather than KTF's raw image, and it
// reaches the platform through an import table instead of a callback struct.
// Those two differences are the whole platform.
package lgt

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/platform/compatibility"
	"github.com/movingwoo/wfeature/internal/platform/detect"
	"github.com/movingwoo/wfeature/internal/zipentry"
)

// What a loader will accept from an archive it has not seen before. An LGT
// title is a few megabytes, so every one of these is far above anything real
// and is a bound rather than a policy: an archive is untrusted input, and the
// only thing these decide is whether a crafted one can make the loader
// allocate without limit before it finds out the archive is wrong.
//
// The per-entry bound alone was not enough. It bounds one file, and a zip that
// declares eight thousand of them is eight thousand times that — so the input,
// the entry count and what the whole thing expands to are all bounded too, the
// way the other two platforms already bound them.
type archiveLimits struct {
	input uint64 // the archive itself
	entry uint64 // one file read out of it
	total uint64 // everything read out of it
	count int    // how many files it may declare
}

var defaultArchiveLimits = archiveLimits{
	input: 128 << 20,
	entry: 64 << 20,
	total: 512 << 20,
	count: 8192,
}

// binaryModuleName is the ELF executable inside the JAR.
const binaryModuleName = "binary.mod"

// Descriptor is the app_info file that sits beside the JAR: the identity the
// handset menu and the save store use.
type Descriptor struct {
	AID    string
	PID    string
	MClass string
	// Fields keeps every key app_info carried, because titles disagree about
	// which ones they set and a Host may want to show them.
	Fields map[string]string
	// A sync export has no carrier PID and reuses the same JAR name.
	syncOwner string
}

// Archive is one LGT game: its descriptor, its ELF module, and the files the
// game reads at runtime.
type Archive struct {
	Descriptor Descriptor
	Module     []byte
	Resources  map[string][]byte
	// Packaged is what the archive carries *beside* the JAR. A handset stored
	// the whole download in the title's own directory, so a file packaged next
	// to the JAR is one the title can open by name — and three local archives
	// ship one: a title's own starting save, a certificate under a Korean
	// directory name, and a thirty-kilobyte data file. Dropping them made a
	// title that asks for its packaged save write a fresh empty one instead,
	// which is not what the handset did.
	//
	// It is kept apart from Resources rather than merged because the JAR is
	// the application and has to win a name collision.
	Packaged map[string][]byte
	// supplemental aliases a unique outer wrapper/AID directory, and a
	// recognized archive's packaged certificate at the bare name its title
	// opens it by (aliasPackagedCertificate). Canonical packaged paths and JAR
	// resources take precedence over these aliases.
	supplemental map[string][]byte
}

// SaveOwner names the directory this title's saves live in. It is the PID,
// which is the key the handset itself filed a title's databases under, so an
// imported save lands where it already belonged instead of having to be
// resolved onto some other identifier.
//
// The PID is the archive's claim about itself, and a repack can get it wrong:
// one archive here carried a PID, a purchase Objectid and a download URL
// copied wholesale from an unrelated title, with only the AID, name and icon
// names edited. Two titles claiming one PID would silently share a save
// directory, so the library checks for that rather than leaving it to be
// discovered by a corrupted save — see SaveOwnerCollisions.
//
// The AID is the fallback for an archive that omits the PID.
//
// The name is one the Hosts accept: a repack's PID that could not be a folder
// is mapped to one that can (backend.AcceptedSaveOwner), and EarlierSaveOwner
// names the directory the command line kept it in before.
func SaveOwner(descriptor Descriptor) string {
	return backend.AcceptedSaveOwner(rawSaveOwner(descriptor))
}

// EarlierSaveOwner names the directory an earlier release kept this title's
// saves in, when it is not the one SaveOwner names; otherwise it is "".
func EarlierSaveOwner(descriptor Descriptor) string {
	return backend.EarlierSaveOwner(rawSaveOwner(descriptor))
}

func rawSaveOwner(descriptor Descriptor) string {
	if descriptor.PID != "" {
		return descriptor.PID
	}
	if descriptor.syncOwner != "" {
		return descriptor.syncOwner
	}
	if descriptor.AID != "" {
		return descriptor.AID
	}
	return "unnamed"
}

// ParseDescriptor reads an app_info file. It is a flat key=value list; the
// keys observed are AID, PID and MClass, and unknown ones are kept rather
// than rejected because a title that carries an extra one is not broken.
func ParseDescriptor(data []byte) (Descriptor, error) {
	descriptor := Descriptor{Fields: make(map[string]string)}
	for _, line := range strings.Split(archiveText(data), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, found := strings.Cut(line, "=")
		if !found {
			key, value, found = strings.Cut(line, ":")
		}
		if !found {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		descriptor.Fields[key] = value
		switch strings.ToLower(key) {
		case "aid":
			descriptor.AID = value
		case "pid":
			descriptor.PID = value
		case "mclass", "main_class", "mainclass":
			descriptor.MClass = value
		}
	}
	if descriptor.AID == "" && descriptor.PID == "" {
		return Descriptor{}, fmt.Errorf("LGT app_info names neither an AID nor a PID")
	}
	return descriptor, nil
}

// Property answers the value app_info gives a key, whatever case either spells
// it in, the way the KTF and SKT descriptors are read: KTF keeps every key upper
// case and upper-cases the one asked for, SKT matches without regard to case.
// The key asked for is trimmed as KTF trims it. The exact spelling wins, and
// among other spellings the first in byte order does, so a descriptor that
// carries two spellings of one key answers the same one every time.
func (descriptor Descriptor) Property(name string) (string, bool) {
	name = strings.TrimSpace(name)
	if value, ok := descriptor.Fields[name]; ok {
		return value, true
	}
	match, found := "", false
	for key := range descriptor.Fields {
		if strings.EqualFold(key, name) && (!found || key < match) {
			match, found = key, true
		}
	}
	if !found {
		return "", false
	}
	return descriptor.Fields[match], true
}

// moduleLoad shares one identification between archive processing, client
// construction and checkpoint validation. A standalone Load starts a new one
// because callers can edit Archive.Module after Open.
type moduleLoad struct {
	archive  *Archive
	revision *compatibility.NativeRevision
}

func (load *moduleLoad) identify() compatibility.NativeRevision {
	if load.revision == nil {
		revision := compatibility.IdentifyNative("lgt", load.archive.Module)
		load.revision = &revision
	}
	return *load.revision
}

// ErrDataOnlyArchive identifies a certificate and local records exported
// separately from the installation. They carry no application or save owner.
var ErrDataOnlyArchive = errors.New("LGT data export has no executable, open the complete application package")

func dataOnlyExport(files map[string][]byte) bool {
	var cert, records bool
	for name, data := range files {
		if path.Base(name) != name || len(data) == 0 {
			return false
		}
		switch {
		case strings.EqualFold(name, "cert.c2s"):
			cert = true
		case strings.EqualFold(path.Ext(name), ".dat"):
			records = true
		case strings.EqualFold(path.Ext(name), ".lst"):
		default:
			return false
		}
	}
	return cert && records
}

// Open reads an LGT archive: a zip holding app_info and the game's JAR.
func Open(data []byte) (*Archive, error) {
	load, err := openModule(data)
	if err != nil {
		return nil, err
	}
	return load.archive, nil
}

func openModule(data []byte) (*moduleLoad, error) {
	files, err := readZIP(data, "LGT archive")
	if err != nil {
		return nil, err
	}
	// A repacked copy can carry everything inside a folder named after the
	// game, which puts app_info one level below where this looks. See
	// internal/zipentry; the JAR read below deliberately does not ask, because
	// a JAR never qualifies.
	files = zipentry.Unwrap(files)
	info, described := files["app_info"]
	var descriptor Descriptor
	var jar []byte
	if described {
		descriptor, err = ParseDescriptor(info)
		if err != nil {
			return nil, err
		}
		jar, err = selectJAR(files, descriptor)
		if err != nil {
			return nil, err
		}
	} else {
		names := make([]string, 0, len(files))
		for name := range files {
			names = append(names, name)
		}
		name := detect.LGTSyncJAR(names, "")
		if name == "" {
			if dataOnlyExport(files) {
				return nil, ErrDataOnlyArchive
			}
			return nil, fmt.Errorf("LGT archive has no app_info")
		}
		jar = files[name]
		if len(jar) > detect.MaxLGTSyncJARSize {
			return nil, fmt.Errorf("LGT sync JAR exceeds %d bytes", detect.MaxLGTSyncJARSize)
		}
	}
	entries, err := readZIP(jar, "LGT JAR")
	if err != nil {
		return nil, err
	}
	module, ok := entries[binaryModuleName]
	if !ok {
		return nil, fmt.Errorf("LGT JAR has no %s", binaryModuleName)
	}
	archive := &Archive{Module: module, Resources: entries}
	load := &moduleLoad{archive: archive}
	if !described {
		if !detect.LGTSyncModule(module) {
			return nil, fmt.Errorf("LGT sync JAR has no ARM executable")
		}
		descriptor.AID = "WEBSYNC1"
		descriptor.syncOwner = "sync-" + load.identify().Digest()[:32]
	}
	delete(entries, binaryModuleName)
	// The JAR itself is not a file the game opens, and neither is the
	// descriptor the loader already read.
	packaged := make(map[string][]byte, len(files))
	for name, data := range files {
		if strings.EqualFold(filepath.Ext(name), ".jar") || name == "app_info" {
			continue
		}
		packaged[name] = data
	}
	supplemental, err := supplementalFiles(packaged, descriptor.AID)
	if err != nil {
		return nil, err
	}
	archive.Descriptor = descriptor
	archive.Packaged = packaged
	archive.supplemental = aliasPackagedCertificate(packaged, supplemental, func() bool {
		return load.identify().Has(compatibility.LGTPackagedCertificate)
	})
	return load, nil
}

// Supplemental handset files may be preserved in one containing directory
// beside the executable JAR. Only the declared application's directory is
// mounted; unrelated application trees are never searched by basename.
func supplementalFiles(files map[string][]byte, aid string) (map[string][]byte, error) {
	root := ""
	for name := range files {
		wrapper, rest, ok := strings.Cut(name, "/")
		if !ok || strings.EqualFold(wrapper, "P") {
			continue
		}
		application, _, ok := strings.Cut(rest, "/")
		if !ok || aid == "" || !strings.EqualFold(application, aid) {
			continue
		}
		candidate := wrapper + "/" + application + "/"
		if root != "" && root != candidate {
			return nil, fmt.Errorf("ambiguous LGT supplemental data directories")
		}
		root = candidate
	}
	if root == "" {
		return nil, nil
	}
	aliases := make(map[string][]byte)
	for name, data := range files {
		if strings.HasPrefix(name, root) {
			aliases[strings.TrimPrefix(name, root)] = data
		}
	}
	return aliases, nil
}

// certificateBareName is the name a recognized title opens its certificate by,
// which its archive ships under a directory rather than at this bare name.
const certificateBareName = "c.nm"

// aliasPackagedCertificate adds the recognized archive's shipped certificate at
// the bare name the title opens it by. A title whose online certificate
// exchange cannot complete offline reads its certificate from a bare name its
// save holds; the archive ships that certificate under a directory of its own,
// where the bare name does not reach it, so a first run stops on the
// certificate dialog. The alias lets the first run read it present instead. A
// certificate the title later writes is a save, which readFile answers before
// any packaged file, so it still wins, and nothing is written to the save here.
//
// It is the one place a packaged file is found by its base name, which
// supplementalFiles never does, and what keeps that narrow is the order of the
// checks: a certificate the declared application's directory already mounts
// stays, the archive has to ship exactly one file of that name inside a
// directory, and only then does recognized check the module revision. The
// loader reuses an identity already calculated for a sync export.
// See docs/history/lgt.md#lgt-new-archives-2026-11-03-packaged-certificate.
func aliasPackagedCertificate(packaged, supplemental map[string][]byte, recognized func() bool) map[string][]byte {
	if _, mounted := supplemental[certificateBareName]; mounted {
		return supplemental
	}
	found := ""
	for name := range packaged {
		if path.Base(name) != certificateBareName || path.Dir(name) == "." {
			continue
		}
		if found != "" {
			// Two certificates: neither is known to be the one.
			return supplemental
		}
		found = name
	}
	if found == "" || !recognized() {
		return supplemental
	}
	if supplemental == nil {
		supplemental = map[string][]byte{}
	}
	supplemental[certificateBareName] = packaged[found]
	return supplemental
}

// selectJAR finds the game's JAR. It is normally named after the AID, but
// repacked archives keep the original JAR next to an edited app_info, and
// naming the classpath after an AID that is not in the archive would leave
// the loader with nothing to read — so the JAR that is actually there wins.
func selectJAR(files map[string][]byte, descriptor Descriptor) ([]byte, error) {
	if descriptor.AID != "" {
		if jar, ok := files[descriptor.AID+".jar"]; ok {
			return jar, nil
		}
	}
	var found []byte
	count := 0
	for name, data := range files {
		if strings.HasSuffix(strings.ToLower(name), ".jar") {
			found = data
			count++
		}
	}
	switch count {
	case 0:
		return nil, fmt.Errorf("LGT archive has no JAR")
	case 1:
		return found, nil
	}
	var executable []byte
	names := make([]string, 0, count)
	for name := range files {
		if !strings.EqualFold(filepath.Ext(name), ".jar") {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	remaining := defaultArchiveLimits.total
	for _, name := range names {
		data := files[name]
		limits := defaultArchiveLimits
		limits.total, limits.entry = remaining, min(limits.entry, remaining)
		entries, err := readZIPWithin(data, "LGT candidate JAR", limits)
		if err != nil {
			return nil, fmt.Errorf("inspect candidate %q: %w", name, err)
		}
		for _, entry := range entries {
			remaining -= uint64(len(entry))
		}
		if _, err := ParseModule(entries[binaryModuleName]); err != nil {
			continue
		}
		if executable != nil {
			return nil, fmt.Errorf("LGT archive has multiple executable JARs")
		}
		executable = data
	}
	if executable != nil {
		return executable, nil
	}
	return nil, fmt.Errorf("LGT archive has no %s.jar and no unique executable among %d JARs", descriptor.AID, count)
}

// Resource reads one packaged file, tolerating the leading slash a guest path
// carries.
func (archive *Archive) Resource(name string) ([]byte, bool) {
	if archive == nil {
		return nil, false
	}
	trimmed, err := safeEntryName(strings.TrimPrefix(archiveText([]byte(name)), "/"))
	if err != nil {
		return nil, false
	}
	names := []string{trimmed}
	if strings.HasPrefix(trimmed, "P/") {
		alias := strings.TrimPrefix(trimmed, "P/")
		if archive.Descriptor.AID != "" {
			alias = strings.TrimPrefix(alias, archive.Descriptor.AID+"/")
		}
		names = append(names, alias)
	}
	base := names[len(names)-1]
	names = append(names, "P/"+base)
	if archive.Descriptor.AID != "" {
		names = append(names, "P/"+archive.Descriptor.AID+"/"+base)
	}
	for _, files := range []map[string][]byte{archive.Resources, archive.Packaged, archive.supplemental} {
		for _, candidate := range names {
			if data, ok := files[candidate]; ok {
				return data, true
			}
			// Choose a stable spelling when a handset's case-insensitive lookup collides.
			matched := ""
			for key := range files {
				if strings.EqualFold(key, candidate) && (matched == "" || key < matched) {
					matched = key
				}
			}
			if matched != "" {
				return files[matched], true
			}
		}
	}
	return nil, false
}

func readZIP(data []byte, what string) (map[string][]byte, error) {
	return readZIPWithin(data, what, defaultArchiveLimits)
}

// readZIPWithin is readZIP with its bounds named, so a test can reach the
// far side of each one without building half a gigabyte to get there.
func readZIPWithin(data []byte, what string, limits archiveLimits) (map[string][]byte, error) {
	if uint64(len(data)) > limits.input {
		return nil, fmt.Errorf("%s exceeds %d input bytes", what, limits.input)
	}
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", what, detect.ContainerError(data, err))
	}
	// The count is checked before anything is read, because the answer is in
	// the directory the reader has already parsed and reading is the expensive
	// half.
	if len(reader.File) > limits.count {
		return nil, fmt.Errorf("%s contains %d entries, limit %d", what, len(reader.File), limits.count)
	}
	entries := make(map[string][]byte, len(reader.File))
	expanded := uint64(0)
	for _, file := range reader.File {
		if file.FileInfo().IsDir() {
			continue
		}
		name, err := safeEntryName(archiveText([]byte(file.Name)))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		if file.UncompressedSize64 > limits.entry {
			return nil, fmt.Errorf("%s entry %q is %d bytes", what, name, file.UncompressedSize64)
		}
		opened, err := file.Open()
		if err != nil {
			return nil, fmt.Errorf("%s entry %q: %w", what, name, err)
		}
		content, err := io.ReadAll(io.LimitReader(opened, int64(limits.entry)+1))
		opened.Close()
		if err != nil {
			return nil, fmt.Errorf("%s entry %q: %w", what, name, err)
		}
		if uint64(len(content)) > limits.entry {
			return nil, fmt.Errorf("%s entry %q exceeds %d bytes", what, name, limits.entry)
		}
		// The declared size is not the read size — a zip may lie about either
		// — so the running total counts what was actually read, and the
		// subtraction is the way round that cannot overflow.
		if uint64(len(content)) > limits.total-expanded {
			return nil, fmt.Errorf("%s expands beyond %d bytes", what, limits.total)
		}
		expanded += uint64(len(content))
		if _, exists := entries[name]; exists {
			return nil, fmt.Errorf("%s duplicate entry %q", what, name)
		}
		entries[name] = content
	}
	return entries, nil
}

// safeEntryName rejects the traversal names a hostile archive would use.
func safeEntryName(name string) (string, error) {
	normalized := strings.ReplaceAll(name, "\\", "/")
	for _, part := range strings.Split(normalized, "/") {
		if part == ".." {
			return "", fmt.Errorf("entry name %q is unsafe", name)
		}
	}
	cleaned := path.Clean(normalized)
	if cleaned == "." || strings.HasPrefix(cleaned, "/") || strings.ContainsAny(cleaned, ":\x00") {
		return "", fmt.Errorf("entry name %q is unsafe", name)
	}
	return cleaned, nil
}

func archiveText(data []byte) string {
	if utf8.Valid(data) {
		return string(data)
	}
	return backend.DecodeEUCKR(data)
}
