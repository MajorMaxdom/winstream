package httpserver

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSafeName(t *testing.T) {
	for in, want := range map[string]string{
		"a.txt": "a.txt", "Übung €.pdf": "Übung €.pdf", `..\..\x.exe`: "x.exe", "../../etc/passwd": "passwd",
		"a:b.txt": "a_b.txt", "..": "Datei", "": "Datei", "x/": "Datei", "con": "_con", "NUL.txt": "_NUL.txt",
		"com1.log": "_com1.log", "command.txt": "command.txt", "ende. . ": "ende", "a\x00b": "a_b", ".bashrc": ".bashrc",
	} {
		if got := safeName(in); got != want {
			t.Errorf("%q: %q statt %q", in, got, want)
		}
	}
	if got := safeName(strings.Repeat("ä", 400) + ".txt"); len([]rune(got)) != 150 || !strings.HasSuffix(got, ".txt") {
		t.Errorf("lang: %d", len([]rune(got)))
	}
}

func TestSaveParts(t *testing.T) {
	dir := t.TempDir()
	in := []string{"a.txt", "a.txt", `..\a.txt`}
	i := 0
	paths, size, err := saveParts(dir, func() (string, io.Reader, error) {
		if i == len(in) {
			return "", nil, io.EOF
		}
		i++
		return in[i-1], strings.NewReader("x" + string(rune('0'+i))), nil
	})
	if err != nil || size != 6 || len(paths) != 3 {
		t.Fatal(paths, size, err)
	}
	for n, want := range map[string]string{"a.txt": "x1", "a (2).txt": "x2", "a (3).txt": "x3"} {
		if b, _ := os.ReadFile(filepath.Join(dir, n)); string(b) != want {
			t.Errorf("%s: %q", n, b)
		}
	}
	if _, _, err := saveParts(dir, func() (string, io.Reader, error) { return "", nil, errors.New("weg") }); err == nil {
		t.Error("Abbruch nicht gemeldet")
	}
}

func TestServeFiles(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "Ordner", "leer"), 0o755)
	one := filepath.Join(dir, "eins ü.txt")
	_ = os.WriteFile(one, []byte("eins"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "Ordner", "zwei.txt"), []byte("zwei"), 0o600)

	w := httptest.NewRecorder()
	serveFiles(w, httptest.NewRequest("GET", "/files", nil), []string{one})
	if w.Body.String() != "eins" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") {
		t.Error(w.Body.String(), w.Header())
	}

	w = httptest.NewRecorder()
	serveFiles(w, httptest.NewRequest("GET", "/files", nil), []string{one, filepath.Join(dir, "Ordner")})
	z, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range z.File {
		names = append(names, f.Name)
	}
	if got := strings.Join(names, "|"); got != "eins ü.txt|Ordner/|Ordner/leer/|Ordner/zwei.txt" {
		t.Error(got)
	}
}

func TestCleanFiles(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"alt", "neu"} {
		_ = os.MkdirAll(filepath.Join(dir, n), 0o700)
	}
	past := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(filepath.Join(dir, "alt"), past, past)
	cleanFiles(dir, 24*time.Hour)
	if e, _ := os.ReadDir(dir); len(e) != 1 || e[0].Name() != "neu" {
		t.Error(e)
	}
}
