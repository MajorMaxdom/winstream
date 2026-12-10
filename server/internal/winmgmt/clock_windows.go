package winmgmt

import (
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"winstream/server/internal/display"
)

// Measuring clock for the glass-to-glass latency: a small window, always on top, in the upper left corner of the
// streamed screen shows the server time as a bar code. The browser reads it from the decoded picture and compares
// it with the server time (synchronized by ping).
//
// Bar code: ClockCells cells of ClockCell×ClockHeight pixels each, cell 0 white, cell 1 black (detection), then
// 32 bits of the server time in milliseconds (UnixMilli mod 2^32), most significant bit first, white = 1.
const (
	ClockCell   = 8
	ClockHeight = 16
	ClockCells  = 34
)

var (
	gdi32                = syscall.NewLazyDLL("gdi32.dll")
	procRegisterClassEx  = user32.NewProc("RegisterClassExW")
	procCreateWindowEx   = user32.NewProc("CreateWindowExW")
	procDefWindowProc    = user32.NewProc("DefWindowProcW")
	procDestroyWindow    = user32.NewProc("DestroyWindow")
	procPeekMessage      = user32.NewProc("PeekMessageW")
	procTranslateMessage = user32.NewProc("TranslateMessage")
	procDispatchMessage  = user32.NewProc("DispatchMessageW")
	procGetDC            = user32.NewProc("GetDC")
	procReleaseDC        = user32.NewProc("ReleaseDC")
	procFillRect         = user32.NewProc("FillRect")
	procSetWindowPos     = user32.NewProc("SetWindowPos")
	procGetStockObject   = gdi32.NewProc("GetStockObject")
	procDwmFlush         = dwmapi.NewProc("DwmFlush")
	clockWndProc         = syscall.NewCallback(func(h, msg, w, l uintptr) uintptr { r, _, _ := procDefWindowProc.Call(h, msg, w, l); return r })
	clockClassOnce       sync.Once
	clockClassName, _    = syscall.UTF16PtrFromString("winstreamClock")
)

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type msgT struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      struct{ X, Y int32 }
	_       uint32
}

// Clock is a running measuring clock.
type Clock struct {
	stop chan struct{}
	done chan struct{}
}

// StartClock shows the measuring clock in the upper left corner of the screen whose position rect returns
// (asked again every second, in case the screen gets replaced).
func StartClock(rect func() (display.Rect, error)) *Clock {
	c := &Clock{stop: make(chan struct{}), done: make(chan struct{})}
	go c.run(rect)
	return c
}

func (c *Clock) Stop() {
	close(c.stop)
	<-c.done
}

func (c *Clock) run(rect func() (display.Rect, error)) {
	defer close(c.done)
	runtime.LockOSThread() // windows belong to the thread that creates them
	defer runtime.UnlockOSThread()

	clockClassOnce.Do(func() {
		wc := wndClassEx{WndProc: clockWndProc, ClassName: clockClassName}
		wc.Size = uint32(unsafe.Sizeof(wc))
		procRegisterClassEx.Call(uintptr(unsafe.Pointer(&wc)))
	})
	const (
		wsPopup        = 0x80000000
		wsVisible      = 0x10000000
		wsExTopmost    = 0x00000008
		wsExTransp     = 0x00000020
		wsExToolWindow = 0x00000080
		wsExNoActivate = 0x08000000
	)
	w, h := uintptr(ClockCells*ClockCell), uintptr(ClockHeight)
	r, _ := rect()
	hwnd, _, _ := procCreateWindowEx.Call(wsExTopmost|wsExTransp|wsExToolWindow|wsExNoActivate,
		uintptr(unsafe.Pointer(clockClassName)), 0, wsPopup|wsVisible,
		uintptr(r.Left), uintptr(r.Top), w, h, 0, 0, 0, 0)
	if hwnd == 0 {
		return
	}
	defer procDestroyWindow.Call(hwnd)

	white, _, _ := procGetStockObject.Call(0) // WHITE_BRUSH
	black, _, _ := procGetStockObject.Call(4) // BLACK_BRUSH
	lastPos := time.Now()
	var m msgT
	for {
		select {
		case <-c.stop:
			return
		default:
		}
		if time.Since(lastPos) > time.Second {
			lastPos = time.Now()
			if nr, err := rect(); err == nil {
				const hwndTopmost = ^uintptr(0)                                                           // -1
				procSetWindowPos.Call(hwnd, hwndTopmost, uintptr(nr.Left), uintptr(nr.Top), w, h, 0x0010) // SWP_NOACTIVATE
			}
		}
		t := uint32(time.Now().UnixMilli())
		dc, _, _ := procGetDC.Call(hwnd)
		for i := 0; i < ClockCells; i++ {
			on := i == 0
			if i >= 2 {
				on = t&(1<<(31-(i-2))) != 0
			}
			b := black
			if on {
				b = white
			}
			cell := display.Rect{Left: int32(i * ClockCell), Top: 0, Right: int32((i + 1) * ClockCell), Bottom: ClockHeight}
			procFillRect.Call(dc, uintptr(unsafe.Pointer(&cell)), b)
		}
		procReleaseDC.Call(hwnd, dc)
		t0 := time.Now()
		procDwmFlush.Call() // wait for the next composition (rate of the monitor)
		if time.Since(t0) < time.Millisecond {
			time.Sleep(4 * time.Millisecond) // DwmFlush does not block (no composition): do not spin
		}
		for {
			if r, _, _ := procPeekMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0, 1); r == 0 { // PM_REMOVE
				break
			}
			procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			procDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
		}
	}
}
