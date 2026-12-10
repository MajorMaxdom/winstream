package winmgmt

import (
	"os"
	"runtime"
	"syscall"
	"testing"
	"unsafe"

	"winstream/server/internal/display"
)

// Fenster, das auf Monitor B maximiert ist, dessen normale Lage aber auf A liegt: Gather(A) muss es holen.
// Braucht zwei Monitore und holt auch fremde Fenster, deshalb nur auf Wunsch: WINSTREAM_GATHER=1.
func TestGatherMaximized(t *testing.T) {
	if os.Getenv("WINSTREAM_GATHER") == "" {
		t.Skip("WINSTREAM_GATHER nicht gesetzt")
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
		t.Skip("zwei Monitore nötig")
	}
	// A = Hauptbildschirm, dort liegen die Fenster des Nutzers meist ohnehin.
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
		t.Skipf("Ausgangslage nicht herstellbar: ist %v, normal %v", pos(), place().NormalPos)
	}
	if n := Gather(ra); n < 1 {
		t.Errorf("verschoben: %d", n)
	}
	if !centerIn(pos(), ra) || place().ShowCmd != swMaximized {
		t.Errorf("Fenster bei %v, show %d, Ziel %v", pos(), place().ShowCmd, ra)
	}
	if n := Gather(ra); n != 0 {
		t.Errorf("zweites Mal verschoben: %d", n)
	}
}
