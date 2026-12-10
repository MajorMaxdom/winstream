package winmgmt

import (
	"os"
	"runtime"
	"syscall"
	"testing"
	"unsafe"

	"winstream/server/internal/display"
)

// Window that is maximized on monitor B while its normal place is on A: Gather(A) has to fetch it.
// Needs two monitors and also moves other windows, so only on request: WINSTREAM_GATHER=1.
func TestGatherMaximized(t *testing.T) {
	if os.Getenv("WINSTREAM_GATHER") == "" {
		t.Skip("WINSTREAM_GATHER not set")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	display.SetDPIAware()
	a, err := display.ResolveAdapter(-1)
	if err != nil {
		t.Fatal(err)
	}
	outs, err := display.Outputs(a)
	if err != nil || len(outs) < 2 {
		t.Skip("needs two monitors")
	}
	// A = primary screen, the user's windows are usually there anyway.
	ra, rb := outs[0].Rect, outs[1].Rect
	if rb.Left == 0 && rb.Top == 0 {
		ra, rb = rb, ra
	}
	class, _ := syscall.UTF16PtrFromString("STATIC")
	title, _ := syscall.UTF16PtrFromString("winstream Test")
	const overlapped = 0x00CF0000
	h, _, err := procCreateWindowEx.Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)), overlapped,
		uintptr(rb.Left+100), uintptr(rb.Top+100), 600, 400, 0, 0, 0, 0)
	if h == 0 {
		t.Fatal(err)
	}
	defer procDestroyWindow.Call(h)
	place := func() windowPlacement {
		wp := windowPlacement{}
		wp.Length = uint32(unsafe.Sizeof(wp))
		procGetWindowPlacement.Call(h, uintptr(unsafe.Pointer(&wp)))
		return wp
	}
	wp := place()
	wp.ShowCmd = swMaximized
	procSetWindowPlacement.Call(h, uintptr(unsafe.Pointer(&wp)))
	wp.NormalPos = display.Rect{Left: ra.Left + 200, Top: ra.Top + 200, Right: ra.Left + 800, Bottom: ra.Top + 600}
	procSetWindowPlacement.Call(h, uintptr(unsafe.Pointer(&wp)))
	pos := func() (r display.Rect) {
		procGetWindowRect.Call(h, uintptr(unsafe.Pointer(&r)))
		return r
	}
	if !centerIn(pos(), rb) || !centerIn(place().NormalPos, ra) {
		t.Skipf("cannot create the starting position: is %v, normal %v", pos(), place().NormalPos)
	}
	if n := Gather(ra); n < 1 {
		t.Errorf("moved: %d", n)
	}
	if !centerIn(pos(), ra) || place().ShowCmd != swMaximized {
		t.Errorf("window at %v, show %d, target %v", pos(), place().ShowCmd, ra)
	}
	if n := Gather(ra); n != 0 {
		t.Errorf("moved a second time: %d", n)
	}
}
