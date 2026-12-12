package detect

import (
	"archive/zip"
	"bytes"
	"io"
	"net/url"
	"path"
	"strings"

	"github.com/movingwoo/wfeature/internal/zipentry"
)

// EZJavaPackage identifies the installed LGT MIDP layout. Its JAD retains
// the carrier download directory even though the installed JAR has a numbered name.
// The URL is metadata. All executable bytes come from the supplied archive.
func EZJavaPackage(reader *zip.Reader) ([]byte, *zip.File) {
	const maxJAD = 64 << 10
	if len(reader.File) > 8192 {
		return nil, nil
	}
	var jad, jar *zip.File
	for _, file := range reader.File {
		if file.FileInfo().IsDir() {
			continue
		}
		name := strings.TrimPrefix(strings.ReplaceAll(file.Name, "\\", "/"), "./")
		switch {
		case strings.EqualFold(path.Base(name), "app_info"), strings.EqualFold(path.Ext(name), ".msd"):
			return nil, nil
		case strings.EqualFold(path.Base(name), "DESC.jad"):
			if jad != nil {
				return nil, nil
			}
			jad = file
		case strings.EqualFold(path.Ext(name), ".jar"):
			number := strings.TrimSuffix(path.Base(name), path.Ext(name))
			if jar != nil || number == "" || strings.Trim(number, "0123456789") != "" {
				return nil, nil
			}
			jar = file
		}
	}
	if jad == nil || jar == nil || jad.UncompressedSize64 > maxJAD {
		return nil, nil
	}
	var names []string
	for _, file := range reader.File {
		if !file.FileInfo().IsDir() {
			names = append(names, strings.TrimPrefix(strings.ReplaceAll(file.Name, "\\", "/"), "./"))
		}
	}
	dir := zipentry.Directory(names)
	if dir == "" {
		dir = "."
	}
	for _, file := range []*zip.File{jad, jar} {
		name := strings.TrimPrefix(strings.ReplaceAll(file.Name, "\\", "/"), "./")
		if name != path.Clean(name) || path.Dir(name) != dir {
			return nil, nil
		}
	}
	stream, err := jad.Open()
	if err != nil {
		return nil, nil
	}
	defer stream.Close()
	data, err := io.ReadAll(io.LimitReader(stream, maxJAD+1))
	if err != nil || len(data) > maxJAD {
		return nil, nil
	}
	var carrier, midp, cldc bool
	for line := range strings.SplitSeq(string(data), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch strings.ToLower(key) {
		case "midlet-jar-url":
			u, err := url.Parse(value)
			carrier = err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && strings.HasPrefix(u.Path, "/ezjava/")
		case "microedition-profile":
			midp = strings.EqualFold(value, "MIDP-1.0")
		case "microedition-configuration":
			cldc = strings.EqualFold(value, "CLDC-1.0") || strings.EqualFold(value, "CLDC-1.1")
		}
	}
	if !carrier || !midp || !cldc {
		return nil, nil
	}
	return data, jar
}

// IsEZJavaArchive selects the MIDP engine after carrier detection.
func IsEZJavaArchive(data []byte) bool {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return false
	}
	_, jar := EZJavaPackage(reader)
	return jar != nil
}
