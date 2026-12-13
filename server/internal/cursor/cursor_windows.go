// Package cursor watches shape and position of the mouse pointer. The browser draws it itself: as part of the
// video it lagged behind the hand by the whole transmission time.
package cursor

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"winstream/server/internal/display"
)

// Shape is the shape of the pointer in pixels of the Windows screen; PNG == nil: pointer invisible.
type Shape struct {
	PNG        []byte
	W, H, X, Y int // size and tip
}

// Event reports a new shape (Shape != nil) or a new position on the desktop.
type Event struct {
	Shape *Shape
	X, Y  int32
}

const pollEvery = 8 * time.Millisecond

// Watcher polls Windows as long as somebody is listening. There are no notifications for this.
type Watcher struct {
	mu   sync.Mutex
	subs map[int]func(Event)
	next int
	last Event // last reported shape and position

	// Secure, if set, returns the pointer position while the secure desktop (UAC dialog, lock screen) has the input.
	// winstream cannot read the pointer there itself.
	Secure func() (x, y int32, ok bool)
}

// Subscribe calls f at once with the known shape and then on every change. f must not block.
func (w *Watcher) Subscribe(f func(Event)) (unsubscribe func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.subs == nil {
		w.subs = map[int]func(Event){}
	}
	id := w.next
	w.next++
	w.subs[id] = f
	if len(w.subs) == 1 {
		w.last = Event{}
		go w.run()
	} else {
		f(w.last)
	}
	return func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		delete(w.subs, id)
	}
}

func (w *Watcher) run() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var handle uintptr
	var dpi uint32
	first := true
	for {
		if w.Secure != nil {
			if x, y, ok := w.Secure(); ok {
				w.secureMove(x, y)
				first = true // afterwards the shape of the normal desktop is sent again
				if !w.wait() {
					return
				}
				continue
			}
		}
		ci, err := info()
		if err == nil { // error: for example a UAC dialog, then the last state stays
			h := ci.Cursor
			if ci.Flags&1 == 0 { // CURSOR_SHOWING
				h = 0
			}
			d := monitorDPI(ci.X, ci.Y)
			var shape *Shape
			if first || h != handle || d != dpi {
				shape = &Shape{}
				if h != 0 {
					if s, err := render(h, d); err == nil {
						shape = s
					} else {
						shape = nil // handle was just destroyed: try again right away
					}
				}
				if shape != nil {
					first, handle, dpi = false, h, d
				}
			}
			w.mu.Lock()
			if shape != nil && w.last.Shape != nil && bytes.Equal(shape.PNG, w.last.Shape.PNG) && shape.X == w.last.Shape.X && shape.Y == w.last.Shape.Y {
				shape = nil
			}
			if moved := ci.X != w.last.X || ci.Y != w.last.Y; shape != nil || moved {
				w.last.X, w.last.Y = ci.X, ci.Y
				if shape != nil {
					w.last.Shape = shape
				}
				for _, f := range w.subs {
					f(Event{shape, ci.X, ci.Y})
				}
			}
			w.mu.Unlock()
		}
		if !w.wait() {
			return
		}
	}
}

// wait sleeps until the next poll and reports whether anybody is still listening.
func (w *Watcher) wait() bool {
	time.Sleep(pollEvery)
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.subs) > 0
}

// secureMove reports the position on the secure desktop. Its pointer shape cannot be read: the last shape stays,
// and if there was none (or an invisible one) the standard arrow is shown.
func (w *Watcher) secureMove(x, y int32) {
	var shape *Shape
	w.mu.Lock()
	last := w.last.Shape
	w.mu.Unlock()
	if last == nil || last.W == 0 {
		if h, _, _ := procLoadCursor.Call(0, 32512); h != 0 { // IDC_ARROW
			shape, _ = render(h, monitorDPI(x, y))
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if shape == nil && x == w.last.X && y == w.last.Y {
		return
	}
	w.last.X, w.last.Y = x, y
	if shape != nil {
		w.last.Shape = shape
	}
	for _, f := range w.subs {
		f(Event{shape, x, y})
	}
}

var (
	user32               = syscall.NewLazyDLL("user32.dll")
	gdi32                = syscall.NewLazyDLL("gdi32.dll")
	shcore               = syscall.NewLazyDLL("shcore.dll")
	procGetCursorInfo    = user32.NewProc("GetCursorInfo")
	procLoadCursor       = user32.NewProc("LoadCursorW")
	procGetIconInfo      = user32.NewProc("GetIconInfo")
	procCopyImage        = user32.NewProc("CopyImage")
	procDestroyCursor    = user32.NewProc("DestroyCursor")
	procMonitorFromPoint = user32.NewProc("MonitorFromPoint")
	procMetricsForDpi    = user32.NewProc("GetSystemMetricsForDpi")
	procGetDC            = user32.NewProc("GetDC")
	procReleaseDC        = user32.NewProc("ReleaseDC")
	procGetDpiForMonitor = shcore.NewProc("GetDpiForMonitor")
	procGetObject        = gdi32.NewProc("GetObjectW")
	procGetDIBits        = gdi32.NewProc("GetDIBits")
	procDeleteObject     = gdi32.NewProc("DeleteObject")
)

type cursorInfo struct {
	Size, Flags uint32
	Cursor      uintptr
	X, Y        int32
}

func info() (cursorInfo, error) {
	ci := cursorInfo{}
	ci.Size = uint32(unsafe.Sizeof(ci))
	if r, _, err := procGetCursorInfo.Call(uintptr(unsafe.Pointer(&ci))); r == 0 {
		return ci, err
	}
	return ci, nil
}

func monitorDPI(x, y int32) uint32 {
	m, _, _ := procMonitorFromPoint.Call(uintptr(uint32(x))|uintptr(uint32(y))<<32, 2) // DEFAULTTONEAREST
	var dx, dy uint32
	if r, _, _ := procGetDpiForMonitor.Call(m, 0, uintptr(unsafe.Pointer(&dx)), uintptr(unsafe.Pointer(&dy))); r != 0 || dx == 0 {
		return 96
	}
	return dx
}

type iconInfo struct {
	Icon        int32
	XHot, YHot  uint32
	Mask, Color uintptr
}

type bitmapT struct {
	Type, W, H, WidthBytes int32
	Planes, BitsPixel      uint16
	Bits                   uintptr
}

type bitmapInfo struct {
	Size          uint32
	W, H          int32
	Planes, Bits  uint16
	Compression   uint32
	SizeImage     uint32
	XPels, YPels  int32
	Used, Importe uint32
	_             [3]uint32
}

// render returns the pointer in the size in which Windows shows it on a monitor with this DPI.
func render(h uintptr, dpi uint32) (*Shape, error) {
	img, x, y, err := pixels(h)
	if err != nil {
		return nil, err
	}
	// Windows returns the basic size. Standard pointers exist as resources in many sizes, CopyImage loads the right one.
	base, _, _ := procMetricsForDpi.Call(13, 96) // SM_CXCURSOR
	want, _, _ := procMetricsForDpi.Call(13, uintptr(dpi))
	if b := img.Bounds(); base > 0 && want != base && uintptr(b.Dx()) == base {
		if c, _, _ := procCopyImage.Call(h, 2, want, want, 0x4000); c != 0 { // IMAGE_CURSOR, LR_COPYFROMRESOURCE
			if big, bx, by, err := pixels(c); err == nil {
				img, x, y = big, bx, by
			}
			procDestroyCursor.Call(c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return &Shape{PNG: buf.Bytes(), W: img.Bounds().Dx(), H: img.Bounds().Dy(), X: x, Y: y}, nil
}

func pixels(h uintptr) (img *image.NRGBA, x, y int, err error) {
	var ii iconInfo
	if r, _, err := procGetIconInfo.Call(h, uintptr(unsafe.Pointer(&ii))); r == 0 {
		return nil, 0, 0, err
	}
	defer procDeleteObject.Call(ii.Mask)
	mask, w, mh, err := bits(ii.Mask)
	if err != nil {
		return nil, 0, 0, err
	}
	if ii.Color == 0 {
		return mono(mask, w, mh/2), int(ii.XHot), int(ii.YHot), nil
	}
	defer procDeleteObject.Call(ii.Color)
	col, cw, ch, err := bits(ii.Color)
	if err != nil {
		return nil, 0, 0, err
	}
	if cw != w || ch != mh {
		mask = nil
	}
	return colored(col, mask, cw, ch), int(ii.XHot), int(ii.YHot), nil
}

// bits reads a bitmap as BGRA, top line first.
func bits(bmp uintptr) (data []byte, w, h int, err error) {
	var b bitmapT
	if r, _, _ := procGetObject.Call(bmp, unsafe.Sizeof(b), uintptr(unsafe.Pointer(&b))); r == 0 || b.W <= 0 || b.H <= 0 || b.W > 1024 || b.H > 2048 {
		return nil, 0, 0, errors.New("pointer image not readable")
	}
	bi := bitmapInfo{W: b.W, H: -b.H, Planes: 1, Bits: 32}
	bi.Size = 40
	data = make([]byte, int(b.W)*int(b.H)*4)
	dc, _, _ := procGetDC.Call(0)
	defer procReleaseDC.Call(0, dc)
	if r, _, _ := procGetDIBits.Call(dc, bmp, 0, uintptr(b.H), uintptr(unsafe.Pointer(&data[0])), uintptr(unsafe.Pointer(&bi)), 0); r == 0 {
		return nil, 0, 0, errors.New("GetDIBits")
	}
	return data, int(b.W), int(b.H), nil
}

// colored builds a coloured pointer. Old ones without alpha channel get their transparency from the mask.
func colored(col, mask []byte, w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	alpha := false
	for i := 3; i < len(col); i += 4 {
		alpha = alpha || col[i] != 0
	}
	for i := 0; i < len(col); i += 4 {
		a := col[i+3]
		if !alpha && (mask == nil || mask[i] == 0) {
			a = 255
		}
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = col[i+2], col[i+1], col[i], a
	}
	return img
}

// mono builds a two-colour pointer: AND in the upper half of the mask, XOR below. The browser cannot "invert"
// (text cursor), such pixels become black with a white border and are visible everywhere.
func mono(mask []byte, w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	inv := make([]bool, w*h)
	for i := range w * h {
		and, xor := mask[i*4] != 0, mask[(w*h+i)*4] != 0
		inv[i] = and && xor
		v := byte(0)
		if xor && !and {
			v = 255
		}
		if !and || xor {
			img.Pix[i*4], img.Pix[i*4+1], img.Pix[i*4+2], img.Pix[i*4+3] = v, v, v, 255
		}
	}
	for y := range h {
		for x := range w {
			if i := y*w + x; img.Pix[i*4+3] == 0 {
				for _, d := range [][2]int{{-1, 0}, {1, 0}, {0, -1}, {0, 1}} {
					if nx, ny := x+d[0], y+d[1]; nx >= 0 && ny >= 0 && nx < w && ny < h && inv[ny*w+nx] {
						img.Pix[i*4], img.Pix[i*4+1], img.Pix[i*4+2], img.Pix[i*4+3] = 255, 255, 255, 255
						break
					}
				}
			}
		}
	}
	return img
}

// Rel converts a desktop position to 0..1 on the monitor.
func Rel(x, y int32, r display.Rect) (fx, fy float64) {
	return float64(x-r.Left) / float64(max(1, r.W()-1)), float64(y-r.Top) / float64(max(1, r.H()-1))
}
