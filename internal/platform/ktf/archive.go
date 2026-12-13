// Package ktf detects and loads KTF application archives and their native
// client.bin images.
package ktf

import (
	"archive/zip"
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/platform/detect"
	"github.com/movingwoo/wfeature/internal/zipentry"
)

const (
	adfPath = "__adf__"

	maxArchiveInputSize = 128 << 20
	maxEntrySize        = uint64(128 << 20)
	maxExpandedSize     = uint64(512 << 20)
	maxEntryCount       = 8192
	maxEntryNameSize    = 4096
	maxADFSize          = 64 << 10
	maxClientMappedSize = uint64(256 << 20)
	maxDescriptorFields = 256
)

type Descriptor struct {
	AID       string
	PID       string
	MainClass string
	// Properties holds every descriptor field by upper-case name, including
	// the three above. Jlet.getAppProperty answers from it, which is what the
	// original runtime reads its manifest values from.
	Properties map[string]string
	// Truncated says the descriptor named more fields than this platform
	// keeps, so a field missing from Properties may still have been written
	// in it. Only a reading that infers something from an absence asks; see
	// PackagedScreen.
	Truncated bool
}

type ClientImage struct {
	Name    string
	Data    []byte
	BSSSize uint32
}

func (image ClientImage) MappedSize() uint64 {
	return uint64(len(image.Data)) + uint64(image.BSSSize)
}

type JAR struct {
	Entries map[string][]byte
	Client  ClientImage
}

type Archive struct {
	Descriptor Descriptor
	JARName    string
	Files      map[string][]byte
	JAR        *JAR
}

// GuestFiles composes the guest filesystem view of the outer archive: every
// file keeps its name, and the private "P/" or "p/" data prefix comes off so
// applications can open those entries by bare name.
func (archive *Archive) GuestFiles() map[string][]byte {
	if archive == nil {
		return nil
	}
	entries := make(map[string][]byte, len(archive.Files))
	for name, data := range archive.Files {
		trimmed := strings.TrimPrefix(strings.TrimPrefix(name, "P/"), "p/")
		entries[trimmed] = data
	}
	return entries
}

// SaveOwner names the directory a game's saves live under. It is the PID,
// not the AID: several distinct games ship the same AID — one local AID is
// shared by four unrelated titles — and a persisted save wins over packaged
// archive data, so an AID-keyed root lets one game's save shadow another
// game's shipped file. PIDs are per title, and the variants of one title (the
// same game reissued with modified drop rates) share a PID, which is the
// sharing we do want. Descriptors without a PID fall back to the AID
// rather than collapsing every such archive into one directory.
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
	return descriptor.AID
}

// ReadDescriptor parses only the archive descriptor. Tools that just need a
// game's identity — the save importer's PID to AID map, for one — skip the
// JAR and client image this way, so a title whose executable this build cannot
// load still contributes its identity.
func ReadDescriptor(data []byte) (Descriptor, error) {
	files, err := readOuterZIP(data)
	if err != nil {
		return Descriptor{}, err
	}
	adf, ok := findEntry(files, adfPath)
	if !ok {
		return Descriptor{}, fmt.Errorf("KTF archive has no %s", adfPath)
	}
	descriptor, err := ParseDescriptor(adf)
	if err != nil {
		return Descriptor{}, fmt.Errorf("parse %s: %w", adfPath, err)
	}
	return descriptor, nil
}

func Open(data []byte) (*Archive, error) {
	files, err := readOuterZIP(data)
	if err != nil {
		return nil, err
	}
	adf, ok := findEntry(files, adfPath)
	if !ok {
		return nil, fmt.Errorf("KTF archive has no %s", adfPath)
	}
	descriptor, err := ParseDescriptor(adf)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", adfPath, err)
	}
	jarName := descriptor.AID + ".jar"
	jarData, ok := findEntry(files, jarName)
	if !ok {
		// Some installers write the payload under the unassigned AID. The
		// descriptor still identifies the application and its save owner.
		var candidate string
		for name := range files {
			if !strings.EqualFold(path.Ext(name), ".jar") {
				continue
			}
			if candidate != "" {
				return nil, fmt.Errorf("KTF archive has no unambiguous AID JAR %q", jarName)
			}
			candidate = name
		}
		if !strings.EqualFold(candidate, "00000000.jar") && !malformedAIDSuffix(descriptor.AID, candidate) {
			return nil, fmt.Errorf("KTF archive has no AID JAR %q", jarName)
		}
		jarName, jarData = candidate, files[candidate]
	}
	jar, err := OpenJAR(jarData)
	if err != nil {
		return nil, fmt.Errorf("open KTF JAR %q: %w", jarName, err)
	}
	if !ok && !bytes.Contains(jar.Client.Data, []byte("\x00"+descriptor.MainClass+"\x00")) {
		return nil, fmt.Errorf("KTF fallback JAR does not name the descriptor's main class %q", descriptor.MainClass)
	}
	return &Archive{
		Descriptor: descriptor,
		JARName:    jarName,
		Files:      files,
		JAR:        jar,
	}, nil
}

// One export has a letter outside the hexadecimal alphabet in the last
// position. Never substitute a different valid AID, even for the same class.
func malformedAIDSuffix(aid, name string) bool {
	if len(aid) != 8 || len(name) != 12 || !strings.EqualFold(aid[:7], name[:7]) {
		return false
	}
	if _, err := strconv.ParseUint(aid, 16, 32); err != nil {
		return false
	}
	c := name[7]
	return 'G' <= c && c <= 'Z' || 'g' <= c && c <= 'z'
}

func OpenJAR(data []byte) (*JAR, error) {
	entries, err := readZIP(data, "KTF JAR")
	if err != nil {
		return nil, err
	}
	var client *ClientImage
	for name, data := range entries {
		if !strings.HasPrefix(name, "client.bin") {
			continue
		}
		bssSize, err := parseBSSSize(name)
		if err != nil {
			return nil, err
		}
		if client != nil {
			return nil, fmt.Errorf("KTF JAR contains multiple client.bin entries %q and %q", client.Name, name)
		}
		candidate := ClientImage{Name: name, Data: data, BSSSize: bssSize}
		if len(candidate.Data) == 0 {
			return nil, fmt.Errorf("KTF client image %q is empty", name)
		}
		if candidate.MappedSize() > maxClientMappedSize {
			return nil, fmt.Errorf("KTF client image %q maps %d bytes, limit %d", name, candidate.MappedSize(), maxClientMappedSize)
		}
		client = &candidate
	}
	if client == nil {
		return nil, fmt.Errorf("KTF JAR has no client.bin<BSS-size> entry")
	}
	return &JAR{Entries: entries, Client: *client}, nil
}

func ParseDescriptor(data []byte) (Descriptor, error) {
	if len(data) > maxADFSize {
		return Descriptor{}, fmt.Errorf("KTF descriptor exceeds %d bytes", maxADFSize)
	}
	values := make(map[string]string)
	truncated := false
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 1024), maxADFSize)
	for scanner.Scan() {
		line := bytes.TrimSuffix(scanner.Bytes(), []byte{'\r'})
		keyBytes, valueBytes, found := bytes.Cut(line, []byte{':'})
		if !found {
			continue
		}
		key := strings.ToUpper(strings.TrimSpace(string(keyBytes)))
		if key == "" {
			continue
		}
		if len(values) >= maxDescriptorFields {
			if _, known := values[key]; !known {
				truncated = true
			}
			continue
		}
		identifying := key == "AID" || key == "PID" || key == "MCLASS"
		valueBytes = bytes.TrimSpace(valueBytes)
		if !utf8.Valid(valueBytes) {
			if identifying {
				return Descriptor{}, fmt.Errorf("KTF descriptor field %s is not UTF-8", key)
			}
			// Descriptors are written on Korean handsets, so a free-form field
			// such as the application title arrives in the platform charset.
			values[key] = backend.DecodeEUCKR(valueBytes)
			continue
		}
		if _, duplicate := values[key]; duplicate && identifying {
			return Descriptor{}, fmt.Errorf("KTF descriptor repeats field %s", key)
		}
		values[key] = string(valueBytes)
	}
	if err := scanner.Err(); err != nil {
		return Descriptor{}, fmt.Errorf("read KTF descriptor: %w", err)
	}

	descriptor := Descriptor{
		AID:        values["AID"],
		PID:        values["PID"],
		MainClass:  strings.ReplaceAll(values["MCLASS"], ".", "/"),
		Properties: values,
		Truncated:  truncated,
	}
	if err := validateSimpleName("AID", descriptor.AID); err != nil {
		return Descriptor{}, err
	}
	// **A descriptor may carry no PID**, and one local archive is the case: the
	// key is there with nothing after it. SaveOwner has always said what
	// happens then — the AID stands in — so refusing the archive here was the
	// loader contradicting its own fallback. What is validated is the value
	// when there is one.
	if descriptor.PID != "" {
		if err := validateSimpleName("PID", descriptor.PID); err != nil {
			return Descriptor{}, err
		}
	}
	if err := validateClassName(descriptor.MainClass); err != nil {
		return Descriptor{}, err
	}
	return descriptor, nil
}

func validateSimpleName(field, value string) error {
	if value == "" {
		return fmt.Errorf("KTF descriptor has no %s", field)
	}
	if len(value) > 255 {
		return fmt.Errorf("KTF descriptor %s exceeds 255 bytes", field)
	}
	if value == "." || value == ".." || strings.ContainsAny(value, "/\\\x00") {
		return fmt.Errorf("KTF descriptor %s %q is not a safe file name", field, value)
	}
	return nil
}

func validateClassName(name string) error {
	if name == "" {
		return fmt.Errorf("KTF descriptor has no MClass")
	}
	if len(name) > 1024 || strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") || strings.Contains(name, "//") || strings.ContainsRune(name, 0) {
		return fmt.Errorf("KTF descriptor MClass %q is invalid", name)
	}
	for _, component := range strings.Split(name, "/") {
		if component == "." || component == ".." {
			return fmt.Errorf("KTF descriptor MClass %q is invalid", name)
		}
	}
	return nil
}

func parseBSSSize(name string) (uint32, error) {
	suffix := strings.TrimPrefix(name, "client.bin")
	if suffix == "" {
		return 0, fmt.Errorf("KTF client image %q has no decimal BSS size", name)
	}
	value, err := strconv.ParseUint(suffix, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("KTF client image %q has invalid BSS size: %w", name, err)
	}
	return uint32(value), nil
}

// readOuterZIP reads the archive itself, as opposed to the JAR inside it. The
// difference is that a repacked copy can have gained a containing folder, and
// the markers this loader looks up by exact name are then one level down. See
// internal/archive: a JAR never qualifies, so only the outer read asks.
func readOuterZIP(data []byte) (map[string][]byte, error) {
	files, err := readZIP(data, "KTF archive")
	if err != nil {
		return nil, err
	}
	return rootAtDescriptor(zipentry.Unwrap(files)), nil
}

// rootAtDescriptor re-roots an archive at the directory its descriptor is in.
//
// **The descriptor is what says where the root is**, and one local copy is a
// dump of the handset's own application directory: `W/exe_info` beside
// `W/apps/<AID>/__adf__` and the rest of the title. Removing one shared
// directory is not enough there — the entries do not share one — and the
// convention behind the shape is the platform's own: the `__env__` file an
// earlier package carries names its private area as `/W/apps/<AID>/P/`.
//
// An archive whose descriptor is already at the root is untouched, and one
// with more than one descriptor is left alone rather than re-rooted at a guess.
func rootAtDescriptor(entries map[string][]byte) map[string][]byte {
	root, found := "", 0
	for name := range entries {
		if !strings.EqualFold(path.Base(name), adfPath) {
			continue
		}
		found++
		root = path.Dir(name)
	}
	if found != 1 || root == "." {
		return entries
	}
	rooted := make(map[string][]byte, len(entries))
	for name, contents := range entries {
		inside, ok := strings.CutPrefix(name, root+"/")
		if !ok {
			continue
		}
		rooted[inside] = contents
	}
	return rooted
}

// outerZIPNames lists an archive's entries without decompressing any of them,
// normalized the way readOuterZIP normalizes them: folders are dropped, an
// unsafe entry refuses the archive, and a folder every entry sits inside is
// removed.
//
// It exists because a Host has to know which generation of package it is
// holding before it opens one, and opening one to find out costs every byte in
// it. The question is answered by the central directory alone, which the zip
// reader has already parsed to find anything at all.
func outerZIPNames(data []byte) ([]string, error) {
	if len(data) > maxArchiveInputSize {
		return nil, fmt.Errorf("KTF archive exceeds %d input bytes", maxArchiveInputSize)
	}
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("open KTF archive: %w", err)
	}
	if len(reader.File) > maxEntryCount {
		return nil, fmt.Errorf("KTF archive contains %d entries, limit %d", len(reader.File), maxEntryCount)
	}
	names := make([]string, 0, len(reader.File))
	for _, file := range reader.File {
		if len(file.Name) > maxEntryNameSize {
			return nil, fmt.Errorf("KTF archive entry name exceeds %d bytes", maxEntryNameSize)
		}
		name, err := safeEntryName(file.Name)
		if err != nil {
			return nil, fmt.Errorf("KTF archive contains unsafe entry: %w", err)
		}
		if file.FileInfo().IsDir() {
			continue
		}
		names = append(names, name)
	}
	if wrapper := zipentry.Directory(names); wrapper != "" {
		for index, name := range names {
			names[index] = strings.TrimPrefix(name, wrapper+"/")
		}
	}
	return names, nil
}

func readZIP(data []byte, label string) (map[string][]byte, error) {
	if len(data) > maxArchiveInputSize {
		return nil, fmt.Errorf("%s exceeds %d input bytes", label, maxArchiveInputSize)
	}
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", label, detect.ContainerError(data, err))
	}
	if len(reader.File) > maxEntryCount {
		return nil, fmt.Errorf("%s contains %d entries, limit %d", label, len(reader.File), maxEntryCount)
	}

	entries := make(map[string][]byte, len(reader.File))
	names := make(map[string]string, len(reader.File))
	var expanded uint64
	for _, file := range reader.File {
		if len(file.Name) > maxEntryNameSize {
			return nil, fmt.Errorf("%s entry name exceeds %d bytes", label, maxEntryNameSize)
		}
		// A folder entry is dropped before its name is checked, because
		// nothing is stored under it and the check is about where content
		// lands. One local archive carries a bare `./` folder entry, which is
		// a path that cleans to nothing and was refusing the whole title.
		if file.FileInfo().IsDir() {
			continue
		}
		entryName := file.Name
		if label == "KTF JAR" {
			entryName = jarResourceName(entryName)
		}
		name, err := safeEntryName(entryName)
		if err != nil {
			return nil, fmt.Errorf("%s contains unsafe entry: %w", label, err)
		}
		folded := strings.ToLower(name)
		if file.UncompressedSize64 > maxEntrySize {
			return nil, fmt.Errorf("%s entry %q is too large (%d bytes)", label, name, file.UncompressedSize64)
		}
		// A duplicate is inflated to be compared, so it is charged like any
		// other entry: without that, copies of one name, which can all point
		// at the same compressed data, asked for unbounded decompression.
		if file.UncompressedSize64 > maxExpandedSize-expanded {
			return nil, fmt.Errorf("%s expands beyond %d bytes", label, maxExpandedSize)
		}
		expanded += file.UncompressedSize64
		if previous, duplicate := names[folded]; duplicate {
			// **What a duplicate entry is dangerous for is the ambiguity**:
			// two entries under one name, and which one a reader takes decides
			// what runs. Identical bytes have no ambiguity to exploit, and one
			// local archive packs its whole image folder twice over, byte for
			// byte. A duplicate that differs is still refused.
			existing, err := readEntry(file)
			if err != nil {
				return nil, fmt.Errorf("read %s entry %q: %w", label, name, err)
			}
			if !bytes.Equal(existing, entries[previous]) {
				return nil, fmt.Errorf("%s contains different entries under one name %q", label, name)
			}
			continue
		}
		names[folded] = name
		contents, err := readEntry(file)
		if err != nil {
			return nil, fmt.Errorf("read %s entry %q: %w", label, name, err)
		}
		entries[name] = contents
	}
	return entries, nil
}

// An older packager and its Java program both call a flat asset directory
// "../res". Give those names an in-archive key before path validation.
func jarResourceName(name string) string {
	if leaf, ok := strings.CutPrefix(name, "../res/"); ok && leaf != "" && leaf != "." && leaf != ".." && !strings.ContainsAny(leaf, "/\\:\x00") {
		return "res/" + leaf
	}
	return name
}

func safeEntryName(name string) (string, error) {
	if strings.ContainsRune(name, 0) {
		return "", fmt.Errorf("entry path contains NUL")
	}
	normalized := strings.ReplaceAll(name, "\\", "/")
	cleaned := path.Clean(normalized)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", fmt.Errorf("entry path %q escapes the archive", name)
	}
	return cleaned, nil
}

func readEntry(file *zip.File) ([]byte, error) {
	reader, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, int64(maxEntrySize)+1))
	if err != nil && (!errors.Is(err, zip.ErrChecksum) || uint64(len(data)) != file.UncompressedSize64 || crc32.ChecksumIEEE(data) != file.CRC32) {
		return nil, err
	}
	if uint64(len(data)) > maxEntrySize {
		return nil, fmt.Errorf("uncompressed entry exceeds %d bytes", maxEntrySize)
	}
	return data, nil
}

func findEntry(entries map[string][]byte, wanted string) ([]byte, bool) {
	for name, entry := range entries {
		if strings.EqualFold(name, wanted) {
			return entry, true
		}
	}
	return nil, false
}
