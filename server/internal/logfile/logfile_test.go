package logfile

import (
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
)

func TestRotate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.log")
	// Wie im Server: Die Kopie des Handles für Panics darf das Umbenennen nicht verhindern.
	l, err := Open(path, 100, func(f *os.File) { _ = debug.SetCrashOutput(f, debug.CrashOptions{}) },
		func() { _ = debug.SetCrashOutput(nil, debug.CrashOptions{}) })
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = debug.SetCrashOutput(nil, debug.CrashOptions{}); l.Close() }()
	line := strings.Repeat("a", 39) + "\n"
	for range 2 {
		_, _ = l.Write([]byte(line))
	}
	_, _ = Append(path).Write([]byte("wache\n"))
	_, _ = l.Write([]byte("neu" + line))
	old, _ := os.ReadFile(path + ".1")
	cur, _ := os.ReadFile(path)
	if string(old) != line+line+"wache\n" || string(cur) != "neu"+line {
		t.Fatalf("alt %q, neu %q", old, cur)
	}
}

// Ist die Datei anderswo offen, geht keine Zeile verloren.
func TestRotateBlocked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.log")
	l, err := Open(path, 50, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, _ = l.Write([]byte(strings.Repeat("a", 45)))
	other, _ := os.Open(path)
	defer other.Close()
	if _, err := l.Write([]byte("wichtig")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); !strings.HasSuffix(string(b), "wichtig") {
		t.Fatalf("Zeile verloren: %q", b)
	}
}
