package webhost

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"time"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/session"
	"golang.org/x/image/draw"
)

const previewEdge = 160

// Capture between rounds on the session owner, before the browser's display
// delay, magnification and overlays. A game can save before its first frame.
func checkpointThumbnail(frame backend.Frame) []byte {
	w, h := frame.Width, frame.Height
	if n, err := backend.RGBAByteLength(w, h); err != nil || len(frame.RGBA) != n {
		return nil
	}
	src := &image.RGBA{Pix: frame.RGBA, Stride: w * 4, Rect: image.Rect(0, 0, w, h)}
	edge := max(w, h)
	if edge > previewEdge {
		// Keep pixel edges sharp on the small game picker.
		scale := func(n int) int { return max(1, int((int64(n)*previewEdge+int64(edge)/2)/int64(edge))) }
		dst := image.NewRGBA(image.Rect(0, 0, scale(w), scale(h)))
		draw.NearestNeighbor.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
		src = dst
	}
	var buf bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestSpeed, BufferPool: pngBuffers}
	if err := encoder.Encode(&buf, src); err != nil {
		return nil
	}
	return buf.Bytes()
}

// Use the same archive identity and account directory as startup restore.
// Merely browsing a game must not migrate its owner or start a runtime.
func (s *Server) serveCheckpointPreview(w http.ResponseWriter, request *http.Request, paths savePaths) {
	securityHeaders(w.Header())
	w.Header().Set("Cache-Control", "no-store")
	if request.Method != http.MethodGet && request.Method != http.MethodHead {
		writeError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	query := request.URL.Query()
	archive, _, err := s.readGameArchive(query.Get("game"))
	if err != nil {
		writeError(w, http.StatusNotFound, "Not Found")
		return
	}
	identity := backend.SaveIdentity(archive)
	// An upload can replace the picker's path while the original archive
	// is still running. The caller's ID only restricts the lookup.
	if query.Has("archive_id") && query.Get("archive_id") != fmt.Sprintf("%x", identity) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	summary, err := session.Inspect(archive)
	if err != nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	directory := startCheckpointDirectory(summary, paths)
	if directory == "" || request.Context().Err() != nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	preview, found, err := backend.NewDirectorySaveStore(directory).CheckpointPreview(identity)
	if err != nil || !found {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if len(preview.Image) > 0 {
		cfg, err := png.DecodeConfig(bytes.NewReader(preview.Image))
		if err != nil || max(cfg.Width, cfg.Height) > previewEdge {
			preview.Image = nil
		}
	}
	data, err := json.Marshal(struct {
		SavedAt time.Time `json:"saved_at"`
		Image   []byte    `json:"image,omitempty"`
	}{preview.SavedAt, preview.Image})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Internal Server Error")
		return
	}
	writeJSONHeaders(w, http.StatusOK, len(data))
	if request.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
}
