// Package clipboard liest und setzt die Windows-Zwischenablage (Text und Bilder) und meldet Änderungen.
// Inhalte gehören nie ins Log.
package clipboard

import (
	"bytes"
	"errors"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

// MaxText begrenzt den übertragenen Text (UTF-16-Einheiten). Größere Inhalte bleiben auf ihrer Seite.
const MaxText = 1_000_000

var (
	user32              = syscall.NewLazyDLL("user32.dll")
	kernel32            = syscall.NewLazyDLL("kernel32.dll")
	procCreateWindowEx  = user32.NewProc("CreateWindowExW")
	procDestroyWindow   = user32.NewProc("DestroyWindow")
	procGetMessage      = user32.NewProc("GetMessageW")
	procDispatchMessage = user32.NewProc("DispatchMessageW")
	procPostMessage     = user32.NewProc("PostMessageW")
	procAddListener     = user32.NewProc("AddClipboardFormatListener")
	procOpen            = user32.NewProc("OpenClipboard")
	procClose           = user32.NewProc("CloseClipboard")
	procEmpty           = user32.NewProc("EmptyClipboard")
	procGetData         = user32.NewProc("GetClipboardData")
	procSetData         = user32.NewProc("SetClipboardData")
	procGetOwner        = user32.NewProc("GetClipboardOwner")
	procSequence        = user32.NewProc("GetClipboardSequenceNumber")
	procFormatAvailable = user32.NewProc("IsClipboardFormatAvailable")
	procRegisterFormat  = user32.NewProc("RegisterClipboardFormatW")
	procGlobalAlloc     = kernel32.NewProc("GlobalAlloc")
	procGlobalFree      = kernel32.NewProc("GlobalFree")
	procGlobalLock      = kernel32.NewProc("GlobalLock")
	procGlobalUnlock    = kernel32.NewProc("GlobalUnlock")
	procGlobalSize      = kernel32.NewProc("GlobalSize")
	procMoveMemory      = kernel32.NewProc("RtlMoveMemory")
	errBusy             = errors.New("Zwischenablage ist von einem anderen Programm belegt")
	errSize             = errors.New("Inhalt der Zwischenablage ist leer oder zu groß")
	errStopped          = errors.New("Zwischenablage nicht verfügbar")
)

const (
	cfDIB             = 8
	cfHDROP           = 15
	cfUnicodeText     = 13
	gmemMoveable      = 2
	wmClipboardUpdate = 0x031D
	wmApp             = 0x8000
	hwndMessage       = ^uintptr(2) // HWND_MESSAGE = -3
)

// Update meldet einen neuen Inhalt.
type Update struct {
	Text  string   // Zeilenenden als \n; leer, wenn der Inhalt kein (übertragbarer) Text ist
	Image uint32   // Nummer für Image(), wenn der Inhalt ein Bild ohne Text ist, sonst 0
	Files []string // Pfade, wenn Dateien kopiert wurden
	Seq   uint32   // Nummer des Inhalts für Files()
	Own   bool     // von winstream selbst gesetzt, also von einem Browser gekommen
}

type request struct {
	fn   func() error
	done chan error
}

type msg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	X, Y    int32
	_       uint32
}

// Clipboard beobachtet die Zwischenablage. Alle Zugriffe laufen über den Thread des Fensters.
type Clipboard struct {
	hwnd   uintptr
	secret uintptr // Format, mit dem Passwortmanager vertrauliche Inhalte markieren
	png    uintptr // Format "PNG" (Browser, Office)
	reqs   chan request

	mu   sync.Mutex
	subs map[int]func(Update)
	next int
}

// Start legt das unsichtbare Fenster an und beginnt zu beobachten. Läuft bis zum Prozessende.
func Start() (*Clipboard, error) {
	c := &Clipboard{reqs: make(chan request, 8), subs: map[int]func(Update){}}
	ready := make(chan error, 1)
	go c.run(ready)
	return c, <-ready
}

// Subscribe ruft fn bei jeder Änderung auf (fn darf nicht blockieren). Die Rückgabe meldet wieder ab.
func (c *Clipboard) Subscribe(fn func(Update)) (cancel func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id := c.next
	c.next++
	c.subs[id] = fn
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.subs, id)
	}
}

// Set legt Text in die Zwischenablage und kehrt erst danach zurück: Ein folgendes Strg+V fügt ihn ein.
func (c *Clipboard) Set(text string) error {
	buf := encode(text)
	b := unsafe.Slice((*byte)(unsafe.Pointer(&buf[0])), len(buf)*2)
	return c.do(func() error { return write(c.hwnd, entry{cfUnicodeText, b}) })
}

// SetImage legt ein PNG-Bild in die Zwischenablage, zusätzlich als DIB für Programme ohne PNG.
func (c *Clipboard) SetImage(p []byte) error {
	dib, err := pngToDIB(p)
	if err != nil {
		return err
	}
	return c.do(func() error { return write(c.hwnd, entry{c.png, p}, entry{cfDIB, dib}) })
}

// Image liefert das Bild mit der Nummer aus Update als PNG; ErrImage, wenn inzwischen etwas anderes kopiert wurde.
func (c *Clipboard) Image(seq uint32) ([]byte, error) {
	var b []byte
	isPNG := false
	err := c.do(func() error {
		if s, _, _ := procSequence.Call(); uint32(s) != seq || !c.hasImage() {
			return ErrImage
		}
		var err error
		if available(c.png) {
			if b, err = read(c.hwnd, c.png, MaxPNG); err == nil && bytes.HasPrefix(b, pngMagic) {
				isPNG = true
				return nil
			}
		}
		b, err = read(c.hwnd, cfDIB, 4*maxPixels+1024)
		return err
	})
	if err != nil || isPNG {
		return b, err
	}
	return dibToPNG(b) // außerhalb des Fenster-Threads: dauert bei großen Bildern
}

// SetFiles legt Dateien in die Zwischenablage, als hätte man sie im Explorer kopiert.
func (c *Clipboard) SetFiles(paths []string) error {
	b := encodeDrop(paths)
	return c.do(func() error { return write(c.hwnd, entry{cfHDROP, b}) })
}

// Files liefert die Pfade zur Nummer aus Update; Fehler, wenn inzwischen etwas anderes kopiert wurde.
func (c *Clipboard) Files(seq uint32) (paths []string, err error) {
	err = c.do(func() error {
		if s, _, _ := procSequence.Call(); uint32(s) != seq || !c.hasFiles() {
			return errFiles
		}
		var err error
		paths, err = readFiles(c.hwnd)
		return err
	})
	return paths, err
}

func readFiles(hwnd uintptr) ([]string, error) {
	b, err := read(hwnd, cfHDROP, 16<<20)
	if err != nil {
		return nil, err
	}
	return decodeDrop(b)
}

// Text und Bilder haben Vorrang: Manche Programme legen zu einem Bild zusätzlich eine temporäre Datei ab.
func (c *Clipboard) hasFiles() bool {
	return !available(c.secret) && !available(cfUnicodeText) && !c.hasImage() && available(cfHDROP)
}

func (c *Clipboard) hasImage() bool {
	return !available(c.secret) && !available(cfUnicodeText) && (available(c.png) || available(cfDIB))
}

func available(format uintptr) bool {
	r, _, _ := procFormatAvailable.Call(format)
	return r != 0
}

// do führt fn auf dem Thread des Fensters aus.
func (c *Clipboard) do(fn func() error) error {
	r := request{fn: fn, done: make(chan error, 1)}
	select {
	case c.reqs <- r:
	default:
		return errBusy
	}
	if ok, _, _ := procPostMessage.Call(c.hwnd, wmApp, 0, 0); ok == 0 {
		return errStopped
	}
	select {
	case err := <-r.done:
		return err
	case <-time.After(3 * time.Second):
		return errBusy
	}
}

func (c *Clipboard) run(ready chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	class, _ := syscall.UTF16PtrFromString("STATIC")
	hwnd, _, err := procCreateWindowEx.Call(0, uintptr(unsafe.Pointer(class)), 0, 0, 0, 0, 0, 0, hwndMessage, 0, 0, 0)
	if hwnd == 0 {
		ready <- err
		return
	}
	defer procDestroyWindow.Call(hwnd)
	if r, _, err := procAddListener.Call(hwnd); r == 0 {
		ready <- err
		return
	}
	// Passwortmanager markieren Inhalte, die Zwischenablage-Monitore nicht verarbeiten sollen.
	register := func(name string) uintptr {
		p, _ := syscall.UTF16PtrFromString(name)
		r, _, _ := procRegisterFormat.Call(uintptr(unsafe.Pointer(p)))
		return r
	}
	c.hwnd, c.secret, c.png = hwnd, register("ExcludeClipboardContentFromMonitorProcessing"), register("PNG")
	ready <- nil

	var m msg
	for {
		r, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		switch m.Message {
		case wmClipboardUpdate:
			c.mu.Lock()
			n := len(c.subs)
			c.mu.Unlock()
			if n == 0 {
				continue
			}
			u := Update{}
			owner, _, _ := procGetOwner.Call()
			u.Own = owner == hwnd
			if c.hasImage() {
				s, _, _ := procSequence.Call()
				u.Image = uint32(s)
			} else if c.hasFiles() {
				s, _, _ := procSequence.Call()
				u.Seq = uint32(s)
				u.Files, _ = readFiles(hwnd)
			} else if !available(c.secret) {
				u.Text = readText(hwnd)
			}
			c.mu.Lock()
			for _, fn := range c.subs {
				fn(u)
			}
			c.mu.Unlock()
		case wmApp:
			select {
			case r := <-c.reqs:
				r.done <- r.fn()
			default:
			}
		default:
			procDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
		}
	}
}

// open wartet kurz, falls ein anderes Programm die Zwischenablage gerade offen hat.
func open(hwnd uintptr) bool {
	for range 20 {
		if r, _, _ := procOpen.Call(hwnd); r != 0 {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

func readText(hwnd uintptr) string {
	if !available(cfUnicodeText) {
		return ""
	}
	b, err := read(hwnd, cfUnicodeText, 2*(MaxText+1))
	if err != nil || len(b) < 2 {
		return ""
	}
	u := unsafe.Slice((*uint16)(unsafe.Pointer(&b[0])), len(b)/2)
	return strings.ReplaceAll(syscall.UTF16ToString(u), "\r\n", "\n")
}

// read kopiert die Daten eines Formats; mehr als max Bytes gelten als zu groß.
func read(hwnd, format, max uintptr) ([]byte, error) {
	if !open(hwnd) {
		return nil, errBusy
	}
	defer procClose.Call()
	h, _, err := procGetData.Call(format)
	if h == 0 {
		return nil, err
	}
	size, _, _ := procGlobalSize.Call(h)
	if size == 0 || size > max {
		return nil, errSize
	}
	p, _, err := procGlobalLock.Call(h)
	if p == 0 {
		return nil, err
	}
	defer procGlobalUnlock.Call(h)
	buf := make([]byte, size)
	procMoveMemory.Call(uintptr(unsafe.Pointer(&buf[0])), p, size)
	return buf, nil
}

type entry struct {
	format uintptr
	data   []byte
}

// write ersetzt den Inhalt durch dieselben Daten in einem oder mehreren Formaten.
func write(hwnd uintptr, entries ...entry) error {
	if !open(hwnd) {
		return errBusy
	}
	defer procClose.Call()
	procEmpty.Call()
	for _, e := range entries {
		h, _, err := procGlobalAlloc.Call(gmemMoveable, uintptr(len(e.data)))
		if h == 0 {
			return err
		}
		p, _, err := procGlobalLock.Call(h)
		if p == 0 {
			procGlobalFree.Call(h)
			return err
		}
		procMoveMemory.Call(p, uintptr(unsafe.Pointer(&e.data[0])), uintptr(len(e.data)))
		procGlobalUnlock.Call(h)
		if r, _, err := procSetData.Call(e.format, h); r == 0 {
			procGlobalFree.Call(h) // sonst gehört der Speicher jetzt Windows
			return err
		}
	}
	return nil
}

// encode liefert nullterminiertes UTF-16 mit Windows-Zeilenenden.
func encode(text string) []uint16 {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\n", "\r\n")
	text = strings.ReplaceAll(text, "\x00", "")
	return append(utf16.Encode([]rune(text)), 0)
}
