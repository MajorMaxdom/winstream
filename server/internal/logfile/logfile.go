// Package logfile writes log files of limited size: when the file is full, it becomes <name>.1.
package logfile

import (
	"os"
	"sync"
)

const MaxSize = 10 << 20

// File keeps the log file open. Panics end up in a separate copy of the handle (debug.SetCrashOutput), so File
// calls opened after every open and closing before every rename (Windows does not rename open files).
type File struct {
	path    string
	max     int64
	opened  func(*os.File)
	closing func()

	mu   sync.Mutex
	f    *os.File
	size int64
}

func Open(path string, max int64, opened func(*os.File), closing func()) (*File, error) {
	l := &File{path: path, max: max, opened: opened, closing: closing}
	if err := l.open(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *File) open() error {
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	l.f, l.size = f, 0
	if st, err := f.Stat(); err == nil {
		l.size = st.Size()
	}
	if l.opened != nil {
		l.opened(f)
	}
	return nil
}

func (l *File) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f != nil && l.size > 0 && l.size+int64(len(p)) > l.max {
		l.rotate()
	}
	if l.f == nil {
		if err := l.open(); err != nil {
			return 0, err
		}
	}
	n, err := l.f.Write(p)
	l.size += int64(n)
	return n, err
}

func (l *File) rotate() {
	if l.closing != nil {
		l.closing()
	}
	l.f.Close()
	l.f = nil
	if os.Rename(l.path, l.path+".1") != nil {
		// Somebody has the file open right now: keep writing and try again after the next megabyte.
		if l.open() == nil {
			l.size = l.max - 1<<20
		}
	}
}

func (l *File) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}

// Append opens the file only for each single line. So the supervisor writes to the same file as the server
// without blocking its renaming.
type Append string

func (a Append) Write(p []byte) (int, error) {
	f, err := os.OpenFile(string(a), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	return f.Write(p)
}
