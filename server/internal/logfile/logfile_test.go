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
	// As in the server: the copy of the handle for panics must not prevent the renaming.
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
	_, _ = Append(path).Write([]byte("watch\n"))
	_, _ = l.Write([]byte("new" + line))
	old, _ := os.ReadFile(path + ".1")
	cur, _ := os.ReadFile(path)
	if string(old) != line+line+"watch\n" || string(cur) != "new"+line {
		t.Fatalf("old %q, new %q", old, cur)
	}
}

// If the file is open elsewhere, no line gets lost.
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
	if _, err := l.Write([]byte("important")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); !strings.HasSuffix(string(b), "important") {
		t.Fatalf("line lost: %q", b)
	}
}
