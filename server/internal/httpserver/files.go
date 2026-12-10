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
	maxUpload = 8 << 30 // bytes per transfer
	filesKeep = 24 * time.Hour
)

// filesDir collects uploaded files. Explorer copies them when pasting, after that they are not needed.
func filesDir() string { return filepath.Join(os.TempDir(), "winstream-files") }

func cleanFiles(dir string, keep time.Duration) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if i, err := e.Info(); err == nil && e.IsDir() && time.Since(i.ModTime()) > keep {
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
}

// setFiles accepts files (multipart/form-data) and puts them into the Windows clipboard.
func (s *Server) setFiles(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxUpload)
	mr, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "expected multipart/form-data", http.StatusBadRequest)
		return
	}
	cleanFiles(filesDir(), filesKeep)
	if err := os.MkdirAll(filesDir(), 0o700); err != nil {
		s.Log.Error("accept files", "err", err)
		http.Error(w, "cannot store the files", http.StatusInternalServerError)
		return
	}
	dir, err := os.MkdirTemp(filesDir(), "")
	if err != nil {
		s.Log.Error("accept files", "err", err)
		http.Error(w, "cannot store the files", http.StatusInternalServerError)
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
		err = errors.New("no files")
	}
	if err == nil {
		err = s.Clip.SetFiles(paths)
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		s.Log.Warn("accept files", "err", err)
		http.Error(w, "not accepted", http.StatusBadRequest)
		return
	}
	s.Log.Info("files received", "remote", r.RemoteAddr, "count", len(paths), "bytes", size)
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

// createUnique creates a new file and never overwrites an existing one ("a.txt", "a (2).txt", …).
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

// safeName turns a file name from the browser into a valid Windows name without a folder.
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
	if r := []rune(name); len(r) > 150 { // room for the folder and " (2)"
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
		return "file"
	case b == "CON", b == "PRN", b == "AUX", b == "NUL", b == "CONIN$", b == "CONOUT$",
		(strings.HasPrefix(b, "COM") || strings.HasPrefix(b, "LPT")) && len([]rune(b)) == 4:
		return "_" + name
	}
	return name
}

// getFiles returns the files copied in Windows: a single one directly, otherwise everything as ZIP.
func (s *Server) getFiles(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	seq, _ := strconv.ParseUint(r.URL.Query().Get("seq"), 10, 32)
	paths, err := s.Clip.Files(uint32(seq))
	if err != nil {
		http.Error(w, "These files are no longer in the clipboard.", http.StatusNotFound)
		return
	}
	s.Log.Info("files fetched", "remote", r.RemoteAddr, "count", len(paths))
	serveFiles(w, r, paths)
}

func serveFiles(w http.ResponseWriter, r *http.Request, paths []string) {
	attach := func(name string) {
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	}
	if len(paths) == 1 {
		f, err := os.Open(paths[0])
		if err != nil {
			http.Error(w, "file not readable", http.StatusNotFound)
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
		// The response is already running: abort, so that the browser does not report an incomplete ZIP as finished.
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
				return nil // do not follow links to other places
			}
			rel, err := filepath.Rel(parent, p)
			if err != nil {
				return err
			}
			i, err := d.Info()
			if err != nil {
				return err
			}
			h := &zip.FileHeader{Name: filepath.ToSlash(rel), Modified: i.ModTime(), Method: zip.Store} // LAN: compressing would be slower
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
