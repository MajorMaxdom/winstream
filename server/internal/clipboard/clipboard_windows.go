// Package clipboard liest und setzt die Windows-Zwischenablage (nur Text) und meldet Änderungen.
// Inhalte gehören nie ins Log.
package clipboard

import (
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
	procFormatAvailable = user32.NewProc("IsClipboardFormatAvailable")
	procRegisterFormat  = user32.NewProc("RegisterClipboardFormatW")
	procGlobalAlloc     = kernel32.NewProc("GlobalAlloc")
	procGlobalFree      = kernel32.NewProc("GlobalFree")
	procGlobalLock      = kernel32.NewProc("GlobalLock")
	procGlobalUnlock    = kernel32.NewProc("GlobalUnlock")
	procGlobalSize      = kernel32.NewProc("GlobalSize")
	procMoveMemory      = kernel32.NewProc("RtlMoveMemory")
	errBusy             = errors.New("Zwischenablage ist von einem anderen Programm belegt")
	errStopped          = errors.New("Zwischenablage nicht verfügbar")
)

const (
	cfUnicodeText     = 13
	gmemMoveable      = 2
	wmClipboardUpdate = 0x031D
	wmApp             = 0x8000
	hwndMessage       = ^uintptr(2) // HWND_MESSAGE = -3
)

// Update meldet einen neuen Inhalt.
type Update struct {
	Text string // Zeilenenden als \n; leer, wenn der Inhalt kein (übertragbarer) Text ist
	Own  bool   // von winstream selbst gesetzt, also von einem Browser gekommen
}

type request struct {
	text string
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
	hwnd uintptr
	reqs chan request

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
	r := request{text: text, done: make(chan error, 1)}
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
	case <-time.After(time.Second):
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
	name, _ := syscall.UTF16PtrFromString("ExcludeClipboardContentFromMonitorProcessing")
	secret, _, _ := procRegisterFormat.Call(uintptr(unsafe.Pointer(name)))
	c.hwnd = hwnd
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
			if s, _, _ := procFormatAvailable.Call(secret); s == 0 {
				u.Text, _ = read(hwnd)
			}
			c.mu.Lock()
			for _, fn := range c.subs {
				fn(u)
			}
			c.mu.Unlock()
		case wmApp:
			select {
			case r := <-c.reqs:
				r.done <- write(hwnd, r.text)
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

func read(hwnd uintptr) (string, error) {
	if r, _, _ := procFormatAvailable.Call(cfUnicodeText); r == 0 {
		return "", nil
	}
	if !open(hwnd) {
		return "", errBusy
	}
	defer procClose.Call()
	h, _, err := procGetData.Call(cfUnicodeText)
	if h == 0 {
		return "", err
	}
	size, _, _ := procGlobalSize.Call(h)
	n := size / 2
	if n == 0 || n > MaxText+1 {
		return "", nil
	}
	p, _, err := procGlobalLock.Call(h)
	if p == 0 {
		return "", err
	}
	defer procGlobalUnlock.Call(h)
	buf := make([]uint16, n)
	procMoveMemory.Call(uintptr(unsafe.Pointer(&buf[0])), p, n*2)
	return strings.ReplaceAll(syscall.UTF16ToString(buf), "\r\n", "\n"), nil
}

func write(hwnd uintptr, text string) error {
	buf := encode(text)
	if !open(hwnd) {
		return errBusy
	}
	defer procClose.Call()
	size := uintptr(len(buf) * 2)
	h, _, err := procGlobalAlloc.Call(gmemMoveable, size)
	if h == 0 {
		return err
	}
	p, _, err := procGlobalLock.Call(h)
	if p == 0 {
		procGlobalFree.Call(h)
		return err
	}
	procMoveMemory.Call(p, uintptr(unsafe.Pointer(&buf[0])), size)
	procGlobalUnlock.Call(h)
	procEmpty.Call()
	if r, _, err := procSetData.Call(cfUnicodeText, h); r == 0 {
		procGlobalFree.Call(h) // sonst gehört der Speicher jetzt Windows
		return err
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
