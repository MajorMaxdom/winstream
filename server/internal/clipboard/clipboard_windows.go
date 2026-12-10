// Package clipboard reads and sets the Windows clipboard (text and images) and reports changes.
// Contents never belong in the log.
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

// MaxText limits the transferred text (UTF-16 units). Larger contents stay on their side.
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
	errBusy             = errors.New("the clipboard is in use by another program")
	errSize             = errors.New("the clipboard is empty or its content is too large")
	errStopped          = errors.New("clipboard not available")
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

// Update reports new content.
type Update struct {
	Text  string   // line ends as \n; empty if the content is not (transferable) text
	Image uint32   // number for Image() if the content is an image without text, otherwise 0
	Files []string // paths, if files were copied
	Seq   uint32   // number of the content for Files()
	Own   bool     // set by winstream itself, so it came from a browser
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

// Clipboard watches the clipboard. All access goes through the thread of the window.
type Clipboard struct {
	hwnd   uintptr
	secret uintptr // format that password managers use to mark confidential content
	png    uintptr // Format "PNG" (Browser, Office)
	reqs   chan request

	mu   sync.Mutex
	subs map[int]func(Update)
	next int
}

// Start creates the invisible window and begins to watch. Runs until the process ends.
func Start() (*Clipboard, error) {
	c := &Clipboard{reqs: make(chan request, 8), subs: map[int]func(Update){}}
	ready := make(chan error, 1)
	go c.run(ready)
	return c, <-ready
}

// Subscribe calls fn on every change (fn must not block). The returned function unsubscribes.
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

// Set puts text into the clipboard and only then returns: a following Ctrl+V pastes it.
func (c *Clipboard) Set(text string) error {
	buf := encode(text)
	b := unsafe.Slice((*byte)(unsafe.Pointer(&buf[0])), len(buf)*2)
	return c.do(func() error { return write(c.hwnd, entry{cfUnicodeText, b}) })
}

// SetImage puts a PNG image into the clipboard, additionally as DIB for programs without PNG.
func (c *Clipboard) SetImage(p []byte) error {
	dib, err := pngToDIB(p)
	if err != nil {
		return err
	}
	return c.do(func() error { return write(c.hwnd, entry{c.png, p}, entry{cfDIB, dib}) })
}

// Image returns the image with the number from Update as PNG; ErrImage if something else has been copied since.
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
	return dibToPNG(b) // outside the window thread: takes a while for large images
}

// SetFiles puts files into the clipboard as if they had been copied in Explorer.
func (c *Clipboard) SetFiles(paths []string) error {
	b := encodeDrop(paths)
	return c.do(func() error { return write(c.hwnd, entry{cfHDROP, b}) })
}

// Files returns the paths for the number from Update; an error if something else has been copied since.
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

// Text and images come first: some programs add a temporary file to an image.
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

// do runs fn on the thread of the window.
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
	// Password managers mark content that clipboard monitors should not process.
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

// open waits briefly in case another program has the clipboard open.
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

// read copies the data of a format; more than max bytes count as too large.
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

// write replaces the content with the same data in one or more formats.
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
			procGlobalFree.Call(h) // otherwise the memory now belongs to Windows
			return err
		}
	}
	return nil
}

// encode returns null-terminated UTF-16 with Windows line ends.
func encode(text string) []uint16 {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\n", "\r\n")
	text = strings.ReplaceAll(text, "\x00", "")
	return append(utf16.Encode([]rune(text)), 0)
}
