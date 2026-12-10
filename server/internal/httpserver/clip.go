package httpserver

import (
	"errors"
	"io"
	"net/http"
	"strconv"

	"winstream/server/internal/clipboard"
)

// Clipboard images use HTTP instead of the WebSocket: there they would hold up the video stream.

// getClipImage returns the image with the number from the clip message as PNG.
func (s *Server) getClipImage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	seq, _ := strconv.ParseUint(r.URL.Query().Get("seq"), 10, 32)
	b, err := s.Clip.Image(uint32(seq))
	if err != nil {
		if !errors.Is(err, clipboard.ErrImage) {
			s.Log.Warn("read image from the clipboard", "err", err)
		}
		http.Error(w, "no image", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(b)
}

// setClipImage puts a PNG into the Windows clipboard. After the response, Ctrl+V pastes it.
func (s *Server) setClipImage(w http.ResponseWriter, r *http.Request) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, clipboard.MaxPNG))
	if err != nil {
		http.Error(w, "too large", http.StatusRequestEntityTooLarge)
		return
	}
	if err := s.Clip.SetImage(b); err != nil {
		code := http.StatusServiceUnavailable
		if errors.Is(err, clipboard.ErrImage) {
			code = http.StatusUnsupportedMediaType
		} else {
			s.Log.Warn("put image into the clipboard", "err", err)
		}
		http.Error(w, "not accepted", code)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
