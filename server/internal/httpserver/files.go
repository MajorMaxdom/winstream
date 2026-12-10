package httpserver

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	maxUpload = 8 << 30 // Bytes pro Übertragung
	filesKeep = 24 * time.Hour
)

// filesDir sammelt hochgeladene Dateien. Der Explorer kopiert sie beim Einfügen, danach sind sie überflüssig.
func filesDir() string { return filepath.Join(os.TempDir(), "winstream-files") }

func cleanFiles(dir string, keep time.Duration) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if i, err := e.Info(); err == nil && e.IsDir() && time.Since(i.ModTime()) > keep {
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
}

// setFiles nimmt Dateien (multipart/form-data) an und legt sie in die Windows-Zwischenablage.
func (s *Server) setFiles(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxUpload)
	mr, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "multipart/form-data erwartet", http.StatusBadRequest)
		return
	}
	cleanFiles(filesDir(), filesKeep)
	if err := os.MkdirAll(filesDir(), 0o700); err != nil {
		s.Log.Error("Dateien annehmen", "err", err)
		http.Error(w, "Ablage nicht möglich", http.StatusInternalServerError)
		return
	}
	dir, err := os.MkdirTemp(filesDir(), "")
	if err != nil {
		s.Log.Error("Dateien annehmen", "err", err)
		http.Error(w, "Ablage nicht möglich", http.StatusInternalServerError)
		return
	}
	paths, size, err := saveParts(dir, func() (string, io.Reader, error) {
		p, err := mr.NextPart()
		if err != nil {
			return "", nil, err
		}
		return p.FileName(), p, nil
	})
	if err == nil && len(paths) == 0 {
		err = errors.New("keine Dateien")
	}
	if err == nil {
		err = s.Clip.SetFiles(paths)
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		s.Log.Warn("Dateien annehmen", "err", err)
		http.Error(w, "nicht übernommen", http.StatusBadRequest)
		return
	}
	s.Log.Info("Dateien angenommen", "remote", r.RemoteAddr, "anzahl", len(paths), "bytes", size)
	w.WriteHeader(http.StatusNoContent)
}

func saveParts(dir string, next func() (string, io.Reader, error)) (paths []string, size int64, err error) {
	for {
		name, body, err := next()
		if errors.Is(err, io.EOF) {
			return paths, size, nil
		}
		if err != nil {
			return paths, size, err
		}
		f, err := createUnique(dir, safeName(name))
		if err != nil {
			return paths, size, err
		}
		n, err := io.Copy(f, body)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return paths, size, err
		}
		size += n
		paths = append(paths, f.Name())
	}
}

// createUnique legt eine neue Datei an und überschreibt nie eine vorhandene ("a.txt", "a (2).txt", …).
func createUnique(dir, name string) (*os.File, error) {
	ext := filepath.Ext(name)
	for i := 1; ; i++ {
		n := name
		if i > 1 {
			n = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), i, ext)
		}
		f, err := os.OpenFile(filepath.Join(dir, n), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil || !errors.Is(err, fs.ErrExist) || i > 10000 {
			return f, err
		}
	}
}

// safeName macht aus einem Dateinamen des Browsers einen gültigen Windows-Namen ohne Verzeichnis.
func safeName(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"|?*`, r) {
			return '_'
		}
		return r
	}, strings.ToValidUTF8(name, "_"))
	if r := []rune(name); len(r) > 150 { // Platz für Verzeichnis und " (2)"
		ext := []rune(filepath.Ext(name))
		if len(ext) > 20 {
			ext = nil
		}
		name = string(r[:150-len(ext)]) + string(ext)
	}
	name = strings.TrimRight(name, ". ")
	base, _, _ := strings.Cut(name, ".")
	switch b := strings.ToUpper(strings.TrimSpace(base)); {
	case name == "":
		return "Datei"
	case b == "CON", b == "PRN", b == "AUX", b == "NUL", b == "CONIN$", b == "CONOUT$",
		(strings.HasPrefix(b, "COM") || strings.HasPrefix(b, "LPT")) && len([]rune(b)) == 4:
		return "_" + name
	}
	return name
}

// getFiles liefert die in Windows kopierten Dateien: eine einzelne direkt, sonst alles als ZIP.
func (s *Server) getFiles(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	seq, _ := strconv.ParseUint(r.URL.Query().Get("seq"), 10, 32)
	paths, err := s.Clip.Files(uint32(seq))
	if err != nil {
		http.Error(w, "Diese Dateien liegen nicht mehr in der Zwischenablage.", http.StatusNotFound)
		return
	}
	s.Log.Info("Dateien abgeholt", "remote", r.RemoteAddr, "anzahl", len(paths))
	serveFiles(w, r, paths)
}

func serveFiles(w http.ResponseWriter, r *http.Request, paths []string) {
	attach := func(name string) {
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	}
	if len(paths) == 1 {
		f, err := os.Open(paths[0])
		if err != nil {
			http.Error(w, "Datei nicht lesbar", http.StatusNotFound)
			return
		}
		defer f.Close()
		if i, err := f.Stat(); err == nil && !i.IsDir() {
			attach(i.Name())
			w.Header().Set("Content-Type", "application/octet-stream")
			http.ServeContent(w, r, "", i.ModTime(), f)
			return
		}
	}
	name := "winstream-" + time.Now().Format("2006-01-02-150405") + ".zip"
	if len(paths) == 1 {
		name = filepath.Base(paths[0]) + ".zip"
	}
	attach(name)
	w.Header().Set("Content-Type", "application/zip")
	if err := writeZip(w, paths); err != nil {
		// Die Antwort läuft schon: abbrechen, damit der Browser kein unvollständiges ZIP als fertig meldet.
		panic(http.ErrAbortHandler)
	}
}

func writeZip(w io.Writer, paths []string) error {
	z := zip.NewWriter(w)
	for _, root := range paths {
		parent := filepath.Dir(root)
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() && !d.Type().IsRegular() {
				return nil // Verknüpfungen auf andere Orte nicht verfolgen
			}
			rel, err := filepath.Rel(parent, p)
			if err != nil {
				return err
			}
			i, err := d.Info()
			if err != nil {
				return err
			}
			h := &zip.FileHeader{Name: filepath.ToSlash(rel), Modified: i.ModTime(), Method: zip.Store} // LAN: Packen wäre langsamer
			if d.IsDir() {
				h.Name += "/"
				_, err = z.CreateHeader(h)
				return err
			}
			out, err := z.CreateHeader(h)
			if err != nil {
				return err
			}
			f, err := os.Open(p)
			if err != nil {
				return err
			}
			defer f.Close()
			_, err = io.Copy(out, f)
			return err
		})
		if err != nil {
			return err
		}
	}
	return z.Close()
}
