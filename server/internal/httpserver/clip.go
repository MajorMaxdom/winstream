package httpserver

import (
	"errors"
	"io"
	"net/http"
	"strconv"

	"winstream/server/internal/clipboard"
)

// Bilder der Zwischenablage laufen per HTTP statt über den WebSocket: Dort würden sie den Videostrom aufhalten.

// getClipImage liefert das Bild mit der Nummer aus der clip-Nachricht als PNG.
func (s *Server) getClipImage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	seq, _ := strconv.ParseUint(r.URL.Query().Get("seq"), 10, 32)
	b, err := s.Clip.Image(uint32(seq))
	if err != nil {
		if !errors.Is(err, clipboard.ErrImage) {
			s.Log.Warn("Bild aus der Zwischenablage lesen", "err", err)
		}
		http.Error(w, "kein Bild", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(b)
}

// setClipImage legt ein PNG in die Windows-Zwischenablage. Nach der Antwort fügt Strg+V es ein.
func (s *Server) setClipImage(w http.ResponseWriter, r *http.Request) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, clipboard.MaxPNG))
	if err != nil {
		http.Error(w, "zu groß", http.StatusRequestEntityTooLarge)
		return
	}
	if err := s.Clip.SetImage(b); err != nil {
		code := http.StatusServiceUnavailable
		if errors.Is(err, clipboard.ErrImage) {
			code = http.StatusUnsupportedMediaType
		} else {
			s.Log.Warn("Bild in die Zwischenablage legen", "err", err)
		}
		http.Error(w, "nicht übernommen", code)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
